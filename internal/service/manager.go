package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"modeldetector/internal/engine"
	"modeldetector/internal/infra"
	"modeldetector/internal/model"
)

const WebDefaultBankID = "gpt"

// Manager owns fingerprint bank configuration, cached banks, enrollment and
// release update state. It is independent of HTTP delivery.
type Manager struct {
	project     string
	mu          sync.RWMutex
	configs     map[string]model.BankConfig
	configOrder []string
	banks       map[string]map[string]any
	unifiedBank map[string]any
	updates     bankUpdates
}

func NewManager(project string) (*Manager, error) {
	if project == "" {
		project = "."
	}
	absolute, err := filepath.Abs(project)
	if err != nil {
		return nil, err
	}
	manager := &Manager{
		project: absolute,
		configs: make(map[string]model.BankConfig),
		banks:   make(map[string]map[string]any),
	}
	manager.loadBuiltinConfigs()
	if err := manager.loadCustomConfigs(); err != nil {
		return nil, err
	}
	for _, bankID := range manager.configOrder {
		bank, err := manager.loadConfiguredBank(bankID)
		if err != nil {
			return nil, err
		}
		manager.banks[bankID] = bank
	}
	if err := manager.loadInferenceBank(filepath.Join(absolute, "data", "unified_bank.json")); err != nil {
		return nil, err
	}
	if manager.unifiedBank == nil || manager.unifiedBank["v6_portable"] == nil {
		if _, err := manager.rebuildGlobalBankLocked(); err != nil {
			return nil, fmt.Errorf("重建统一指纹库：%w", err)
		}
	}
	return manager, nil
}

// NewSnapshotManager loads only the active inference bank snapshot. It is used
// by the standalone static file server.
func NewSnapshotManager(project, baseline string) (*Manager, error) {
	absolute, err := filepath.Abs(project)
	if err != nil {
		return nil, err
	}
	manager := &Manager{project: absolute}
	if err := manager.loadInferenceBank(baseline); err != nil {
		return nil, err
	}
	return manager, nil
}

func (s *Manager) ProjectDir() string { return s.project }

func (s *Manager) loadBuiltinConfigs() {
	for _, bankID := range []string{"gpt", "claude"} {
		s.configOrder = append(s.configOrder, bankID)
		label := strings.ToUpper(bankID)
		if bankID == "claude" {
			label = "Claude"
		}
		s.configs[bankID] = model.BankConfig{
			Label:    label,
			BankFile: trainingPath(s.project, bankID+"_bank.json"),
			DataFile: trainingPath(s.project, bankID+"_reference.jsonl"),
		}
	}
}

// Prefer private training files while retaining existing pre-upgrade data.
func trainingPath(project, name string) string {
	local := filepath.Join(project, "data", "local", name)
	if _, err := os.Stat(local); !errors.Is(err, os.ErrNotExist) {
		return local
	}
	return filepath.Join(project, "data", name)
}

func (s *Manager) localBankFile() string {
	return filepath.Join(s.project, "data", "local", "unified_bank.json")
}

func (s *Manager) loadCustomConfigs() error {
	data, err := os.ReadFile(trainingPath(s.project, "custom_banks.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var items []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	if err := json.Unmarshal(data, &items); err != nil {
		return fmt.Errorf("解析自定义指纹库配置：%w", err)
	}
	for _, item := range items {
		if _, exists := s.configs[item.ID]; !exists {
			s.configOrder = append(s.configOrder, item.ID)
		}
		s.configs[item.ID] = model.BankConfig{
			Label:    item.Label,
			BankFile: trainingPath(s.project, item.ID+"_bank.json"),
			DataFile: trainingPath(s.project, item.ID+"_reference.jsonl"),
			Custom:   true,
		}
	}
	return nil
}

func (s *Manager) loadConfiguredBank(bankID string) (map[string]any, error) {
	config := s.configs[bankID]
	if _, err := os.Stat(config.BankFile); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	bank, err := engine.LoadBank(config.BankFile)
	if err != nil {
		return nil, err
	}
	bank["family_name"] = config.Label
	return bank, nil
}

func (s *Manager) saveCustomConfigsLocked() error {
	items := make([]map[string]any, 0)
	for _, bankID := range s.configOrder {
		config := s.configs[bankID]
		if config.Custom {
			items = append(items, map[string]any{"id": bankID, "label": config.Label})
		}
	}
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	return infra.AtomicWrite(filepath.Join(s.project, "data", "local", "custom_banks.json"), append(data, '\n'))
}

func (s *Manager) globalReferenceRowsLocked() ([]map[string]any, error) {
	rows := make([]map[string]any, 0)
	for _, bankID := range s.configOrder {
		config := s.configs[bankID]
		fileRows, err := engine.ReadRows(config.DataFile)
		if err != nil {
			return nil, err
		}
		for _, row := range fileRows {
			row["family_id"] = bankID
			row["family_name"] = config.Label
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func (s *Manager) rebuildGlobalBankLocked() (map[string]any, error) {
	rows, err := s.globalReferenceRowsLocked()
	if err != nil {
		return nil, err
	}
	bank, err := engine.BuildBank(rows)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bank)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if err := infra.AtomicWrite(s.localBankFile(), data); err != nil {
		return nil, err
	}
	s.useLocalBank(bank)
	return bank, nil
}

func (s *Manager) RebuildGlobalBank() (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rebuildGlobalBankLocked()
}

func (s *Manager) IndexData() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	banks := s.allBankSummariesLocked()
	return map[string]any{
		"Banks": banks, "Bank": banks[WebDefaultBankID], "Unified": s.summarizedUnifiedBankLocked(), "DefaultBankID": WebDefaultBankID,
	}
}

func (s *Manager) Analyze(outputs []map[string]any, options model.AnalysisOptions) (map[string]any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result, err := engine.AnalyzeGlobalOutputs(outputs, s.unifiedBank, options)
	if err == nil {
		result["bank"] = s.summarizedUnifiedBankLocked()
	}
	return result, err
}

func (s *Manager) AnalyzeWithBank(outputs []map[string]any) (map[string]any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return engine.AnalyzeGlobalOutputs(outputs, s.unifiedBank)
}

func (s *Manager) UnifiedSnapshot() (map[string]any, map[string]any) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.unifiedBank, s.summarizedUnifiedBankLocked()
}

func (s *Manager) ActiveBank() (map[string]any, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.unifiedBank, s.updates.current.Version
}

func (s *Manager) BankByID(bankID string) (map[string]any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if bankID == "" {
		bankID = WebDefaultBankID
	}
	if _, ok := s.configs[bankID]; !ok {
		return nil, fmt.Errorf("未知指纹库：%s", bankID)
	}
	return s.summarizedBankLocked(bankID), nil
}

func (s *Manager) BankSummaries() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.allBankSummariesLocked()
}

func (s *Manager) CreateBank(label string) (map[string]any, int, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, 400, errors.New("请输入指纹库名称")
	}
	bankID := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(label), "-"), "-")
	if bankID == "" {
		raw := make([]byte, 3)
		if _, err := rand.Read(raw); err != nil {
			return nil, 500, err
		}
		bankID = "bank-" + hex.EncodeToString(raw)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.configs[bankID]; exists || bankID == "unified" {
		return nil, 400, errors.New("同名指纹库已存在")
	}
	config := model.BankConfig{
		Label: label, BankFile: filepath.Join(s.project, "data", "local", bankID+"_bank.json"),
		DataFile: filepath.Join(s.project, "data", "local", bankID+"_reference.jsonl"), Custom: true,
	}
	if err := os.MkdirAll(filepath.Dir(config.DataFile), 0o755); err != nil {
		return nil, 500, err
	}
	file, err := os.OpenFile(config.DataFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, 500, err
	}
	if file != nil {
		file.Close()
	}
	s.configs[bankID] = config
	s.configOrder = append(s.configOrder, bankID)
	s.banks[bankID] = nil
	if err := s.saveCustomConfigsLocked(); err != nil {
		return nil, 500, err
	}
	return map[string]any{
		"bank": s.summarizedBankLocked(bankID), "banks": s.allBankSummariesLocked(), "unified": s.summarizedUnifiedBankLocked(),
	}, 200, nil
}

// Seed a writable training set on first use. Neither adding a fingerprint nor
// rebuilding should change a tracked file or expose newly collected answers.
func (s *Manager) prepareTrainingLocked(id string) (model.BankConfig, error) {
	config := s.configs[id]
	dir := filepath.Join(s.project, "data", "local")
	if filepath.Dir(config.DataFile) != dir {
		data, err := os.ReadFile(config.DataFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return config, err
		}
		config.DataFile = filepath.Join(dir, id+"_reference.jsonl")
		if err := infra.AtomicWrite(config.DataFile, data); err != nil {
			return config, err
		}
	}
	config.BankFile = filepath.Join(dir, id+"_bank.json")
	s.configs[id] = config
	return config, nil
}

func (s *Manager) RunAutomaticEnrollment(ctx context.Context, bankID, baseURL, apiKey, apiModel, modelLabel string, temperature *float64, sampleCount int) (map[string]any, error) {
	s.mu.Lock()
	resolvedID := bankID
	if resolvedID == "" {
		resolvedID = WebDefaultBankID
	}
	_, ok := s.configs[resolvedID]
	var config model.BankConfig
	var err error
	if !ok {
		err = fmt.Errorf("未知指纹库：%s", resolvedID)
	} else {
		config, err = s.prepareTrainingLocked(resolvedID)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if sampleCount == 0 {
		sampleCount = 36
	}
	result, err := EnrollAutomatic(ctx, AutomaticEnrollmentRequest{
		BaseURL: strings.TrimSpace(baseURL), APIKey: apiKey,
		APIModel: strings.TrimSpace(apiModel), ModelLabel: strings.TrimSpace(modelLabel),
		SampleCount: sampleCount, Temperature: temperature, APIFormat: APIFormatAuto,
		Store: EnrollmentStore{DataFile: config.DataFile, BankFile: config.BankFile, BankID: resolvedID}, Provider: "api",
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.banks[resolvedID], err = s.loadConfiguredBank(resolvedID)
	if err == nil {
		_, err = s.rebuildGlobalBankLocked()
	}
	if err != nil {
		return nil, err
	}
	result["bank"] = s.summarizedBankLocked(resolvedID)
	result["unified"] = s.summarizedUnifiedBankLocked()
	return result, nil
}

func (s *Manager) summarizedBankLocked(bankID string) map[string]any {
	config := s.configs[bankID]
	bank := s.banks[bankID]
	var summary map[string]any
	if bank != nil {
		summary = EnrollmentBankSummary(bank)
	} else {
		summary = map[string]any{"model_count": 0, "response_count": 0, "number_count": 0, "models": []any{}, "calibration": map[string]any{}}
	}
	summary["id"] = bankID
	summary["label"] = config.Label
	return summary
}

func (s *Manager) allBankSummariesLocked() map[string]any {
	summaries := make(map[string]any, len(s.configOrder))
	for _, bankID := range s.configOrder {
		summaries[bankID] = s.summarizedBankLocked(bankID)
	}
	return summaries
}

func (s *Manager) summarizedUnifiedBankLocked() map[string]any {
	if s.unifiedBank != nil && len(model.ObjectSlice(s.unifiedBank["models"])) > 0 {
		families := make(map[string][]map[string]any)
		familyOrder := make([]string, 0)
		responseCount := 0
		for _, m := range model.ObjectSlice(s.unifiedBank["models"]) {
			familyID := model.StringValue(m["family"])
			if familyID == "" {
				familyID = "models"
			}
			if _, ok := families[familyID]; !ok {
				familyOrder = append(familyOrder, familyID)
			}
			families[familyID] = append(families[familyID], m)
			responseCount += model.IntValue(m["response_count"])
		}
		familySummaries := make([]any, 0, len(familyOrder))
		for _, familyID := range familyOrder {
			label := familyID
			if config, ok := s.configs[familyID]; ok {
				label = config.Label
			}
			familySummaries = append(familySummaries, map[string]any{"id": familyID, "label": label, "model_count": len(families[familyID])})
		}
		return map[string]any{
			"id": "unified", "label": "全部指纹", "model_count": len(model.ObjectSlice(s.unifiedBank["models"])),
			"response_count": responseCount, "family_count": len(families), "families": familySummaries,
		}
	}
	activeIDs := make([]string, 0)
	for _, bankID := range s.configOrder {
		bank := s.banks[bankID]
		if bank != nil && len(model.ObjectSlice(bank["models"])) > 0 {
			activeIDs = append(activeIDs, bankID)
		}
	}
	sort.Strings(activeIDs)
	modelCount, responseCount := 0, 0
	families := make([]any, 0, len(activeIDs))
	for _, bankID := range activeIDs {
		summary := s.summarizedBankLocked(bankID)
		modelCount += model.IntValue(summary["model_count"])
		responseCount += model.IntValue(summary["response_count"])
		families = append(families, map[string]any{"id": bankID, "label": summary["label"], "model_count": summary["model_count"]})
	}
	return map[string]any{
		"id": "unified", "label": "全部指纹", "model_count": modelCount, "response_count": responseCount,
		"family_count": len(activeIDs), "families": families,
	}
}
