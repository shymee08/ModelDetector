package modeldetector

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

const WebDefaultBankID = "gpt"

type BankConfig struct {
	Label    string
	BankFile string
	DataFile string
	Custom   bool
}

type Server struct {
	project     string
	mu          sync.RWMutex
	configs     map[string]BankConfig
	configOrder []string
	banks       map[string]map[string]any
	unifiedBank map[string]any
	updates     bankUpdates
	index       *template.Template
	mux         *http.ServeMux
}

func NewServer(project string) (*Server, error) {
	if project == "" {
		project = "."
	}
	absolute, err := filepath.Abs(project)
	if err != nil {
		return nil, err
	}
	server := &Server{
		project: absolute,
		configs: make(map[string]BankConfig),
		banks:   make(map[string]map[string]any),
	}
	server.loadBuiltinConfigs()
	if err := server.loadCustomConfigs(); err != nil {
		return nil, err
	}
	for _, bankID := range server.configOrder {
		bank, err := server.loadConfiguredBank(bankID)
		if err != nil {
			return nil, err
		}
		server.banks[bankID] = bank
	}
	if err := server.loadInferenceBank(filepath.Join(absolute, "data", "unified_bank.json")); err != nil {
		return nil, err
	}
	if server.unifiedBank == nil || server.unifiedBank["v6_portable"] == nil {
		if _, err := server.rebuildGlobalBankLocked(); err != nil {
			return nil, fmt.Errorf("重建统一指纹库：%w", err)
		}
	}
	functions := template.FuncMap{
		"json": func(value any) (template.JS, error) {
			data, err := json.Marshal(value)
			return template.JS(data), err
		},
	}
	server.index, err = template.New("index.html").Funcs(functions).ParseFiles(filepath.Join(absolute, "templates", "index.html"))
	if err != nil {
		return nil, fmt.Errorf("加载页面模板：%w", err)
	}
	server.routes()
	return server, nil
}

func (s *Server) loadBuiltinConfigs() {
	for _, bankID := range []string{"gpt", "claude"} {
		s.configOrder = append(s.configOrder, bankID)
		label := strings.ToUpper(bankID)
		if bankID == "claude" {
			label = "Claude"
		}
		s.configs[bankID] = BankConfig{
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

func (s *Server) localBankFile() string {
	return filepath.Join(s.project, "data", "local", "unified_bank.json")
}

func (s *Server) loadCustomConfigs() error {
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
		s.configs[item.ID] = BankConfig{
			Label:    item.Label,
			BankFile: trainingPath(s.project, item.ID+"_bank.json"),
			DataFile: trainingPath(s.project, item.ID+"_reference.jsonl"),
			Custom:   true,
		}
	}
	return nil
}

func (s *Server) loadConfiguredBank(bankID string) (map[string]any, error) {
	config := s.configs[bankID]
	if _, err := os.Stat(config.BankFile); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	bank, err := LoadBank(config.BankFile)
	if err != nil {
		return nil, err
	}
	bank["family_name"] = config.Label
	return bank, nil
}

func (s *Server) saveCustomConfigsLocked() error {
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
	return atomicWrite(filepath.Join(s.project, "data", "local", "custom_banks.json"), append(data, '\n'))
}

func (s *Server) globalReferenceRowsLocked() ([]map[string]any, error) {
	rows := make([]map[string]any, 0)
	for _, bankID := range s.configOrder {
		config := s.configs[bankID]
		fileRows, err := ReadRows(config.DataFile)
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

func (s *Server) rebuildGlobalBankLocked() (map[string]any, error) {
	rows, err := s.globalReferenceRowsLocked()
	if err != nil {
		return nil, err
	}
	bank, err := BuildBank(rows)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bank)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if err := atomicWrite(s.localBankFile(), data); err != nil {
		return nil, err
	}
	s.useLocalBank(bank)
	return bank, nil
}

func (s *Server) routes() {
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("GET /static/data/unified_bank.json", s.serveActiveBank)
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.Dir(filepath.Join(s.project, "static")))))
	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /api/challenges", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"challenges": GenerateChallenges(3)})
	})
	s.mux.HandleFunc("POST /api/analyze", s.handleAnalyze)
	s.mux.HandleFunc("POST /api/test/auto", s.handleAutomaticTest)
	s.mux.HandleFunc("POST /api/test/probe", s.handleTestProbe)
	s.mux.HandleFunc("GET /api/bank/update", s.handleBankUpdate)
	s.mux.HandleFunc("POST /api/bank/update", s.handleBankUpdate)
	s.mux.HandleFunc("GET /api/bank", s.handleGetBank)
	s.mux.HandleFunc("GET /api/banks", s.handleGetBanks)
	s.mux.HandleFunc("POST /api/banks", s.handleCreateBank)
	s.mux.HandleFunc("POST /api/enroll/auto", s.handleAutomaticEnrollment)
}

func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) RebuildGlobalBank() (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rebuildGlobalBankLocked()
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	banks := s.allBankSummariesLocked()
	data := map[string]any{
		"Banks": banks, "Bank": banks[WebDefaultBankID], "Unified": s.summarizedUnifiedBankLocked(), "DefaultBankID": WebDefaultBankID,
	}
	s.mu.RUnlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.index.ExecuteTemplate(w, "index.html", data); err != nil {
		return
	}
}

func (s *Server) handleAnalyze(w http.ResponseWriter, r *http.Request) {
	payload, err := decodePayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	outputs := objectSlice(payload["outputs"])
	options, err := analysisOptions(payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.mu.RLock()
	result, err := AnalyzeGlobalOutputs(outputs, s.unifiedBank, options)
	if err == nil {
		result["bank"] = s.summarizedUnifiedBankLocked()
	}
	s.mu.RUnlock()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleAutomaticTest(w http.ResponseWriter, r *http.Request) {
	payload, err := decodePayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	temperature, err := requestedTemperature(payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	concurrency, err := requestedConcurrency(payload, 3)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.mu.RLock()
	bank := s.unifiedBank
	summary := s.summarizedUnifiedBankLocked()
	s.mu.RUnlock()
	result, err := TestAutomatic(r.Context(), AutomaticTestRequest{
		BaseURL: strings.TrimSpace(stringValue(payload["base_url"])), APIKey: stringValue(payload["api_key"]),
		APIModel: strings.TrimSpace(stringValue(payload["api_model"])), Temperature: temperature,
		Bank: bank, APIFormat: APIFormatAuto, Concurrency: concurrency,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	result["bank"] = summary
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleTestProbe(w http.ResponseWriter, r *http.Request) {
	payload, err := decodePayload(r)
	if err == nil {
		var temperature *float64
		temperature, err = requestedTemperature(payload)
		if err == nil {
			var text string
			text, err = RequestCompletion(r.Context(), CompletionRequest{
				BaseURL: strings.TrimSpace(stringValue(payload["base_url"])), APIKey: stringValue(payload["api_key"]),
				APIModel: strings.TrimSpace(stringValue(payload["api_model"])), Prompt: stringValue(payload["prompt"]),
				Temperature: temperature, APIFormat: APIFormatAuto,
			})
			if err == nil {
				expectedCount := intValue(payload["expected_count"])
				parsed := len(ParseNumbers(text))
				minimum := max(80, int(math.Ceil(float64(expectedCount)*0.55)))
				writeJSON(w, http.StatusOK, map[string]any{
					"text": text, "parsed_numbers": parsed, "minimum_numbers": minimum, "accepted": parsed >= minimum,
				})
				return
			}
		}
	}
	writeError(w, http.StatusBadGateway, err)
}

func (s *Server) requestedBankID(payload map[string]any, query string) (string, error) {
	bankID := stringValue(payload["bank_id"])
	if bankID == "" {
		bankID = query
	}
	if bankID == "" {
		bankID = WebDefaultBankID
	}
	if _, ok := s.configs[bankID]; !ok {
		return "", fmt.Errorf("未知指纹库：%s", bankID)
	}
	return bankID, nil
}

func (s *Server) handleGetBank(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bankID, err := s.requestedBankID(nil, r.URL.Query().Get("bank_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, s.summarizedBankLocked(bankID))
}

func (s *Server) handleGetBanks(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, http.StatusOK, s.allBankSummariesLocked())
}

func (s *Server) handleCreateBank(w http.ResponseWriter, r *http.Request) {
	payload, err := decodePayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	label := strings.TrimSpace(stringValue(payload["label"]))
	if label == "" {
		writeError(w, http.StatusBadRequest, errors.New("请输入指纹库名称"))
		return
	}
	bankID := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(label), "-"), "-")
	if bankID == "" {
		bytes := make([]byte, 3)
		if _, err := rand.Read(bytes); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		bankID = "bank-" + hex.EncodeToString(bytes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.configs[bankID]; exists || bankID == "unified" {
		writeError(w, http.StatusBadRequest, errors.New("同名指纹库已存在"))
		return
	}
	config := BankConfig{
		Label: label, BankFile: filepath.Join(s.project, "data", "local", bankID+"_bank.json"),
		DataFile: filepath.Join(s.project, "data", "local", bankID+"_reference.jsonl"), Custom: true,
	}
	if err := os.MkdirAll(filepath.Dir(config.DataFile), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	file, err := os.OpenFile(config.DataFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil && !errors.Is(err, os.ErrExist) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if file != nil {
		file.Close()
	}
	s.configs[bankID] = config
	s.configOrder = append(s.configOrder, bankID)
	s.banks[bankID] = nil
	if err := s.saveCustomConfigsLocked(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bank": s.summarizedBankLocked(bankID), "banks": s.allBankSummariesLocked(), "unified": s.summarizedUnifiedBankLocked(),
	})
}

// Seed a writable training set on first use. Neither adding a fingerprint nor
// rebuilding should change a tracked file or expose newly collected answers.
func (s *Server) prepareTrainingLocked(id string) (BankConfig, error) {
	config := s.configs[id]
	dir := filepath.Join(s.project, "data", "local")
	if filepath.Dir(config.DataFile) != dir {
		data, err := os.ReadFile(config.DataFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return config, err
		}
		config.DataFile = filepath.Join(dir, id+"_reference.jsonl")
		if err := atomicWrite(config.DataFile, data); err != nil {
			return config, err
		}
	}
	config.BankFile = filepath.Join(dir, id+"_bank.json")
	s.configs[id] = config
	return config, nil
}

func (s *Server) handleAutomaticEnrollment(w http.ResponseWriter, r *http.Request) {
	payload, err := decodePayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	temperature, err := requestedTemperature(payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	bankID, err := s.requestedBankID(payload, r.URL.Query().Get("bank_id"))
	var config BankConfig
	if err == nil {
		config, err = s.prepareTrainingLocked(bankID)
	}
	s.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	sampleCount := intValue(payload["sample_count"])
	if sampleCount == 0 {
		sampleCount = 36
	}
	result, err := EnrollAutomatic(r.Context(), AutomaticEnrollmentRequest{
		BaseURL: strings.TrimSpace(stringValue(payload["base_url"])), APIKey: stringValue(payload["api_key"]),
		APIModel: strings.TrimSpace(stringValue(payload["api_model"])), ModelLabel: strings.TrimSpace(stringValue(payload["model_label"])),
		SampleCount: sampleCount, Temperature: temperature, APIFormat: APIFormatAuto,
		Store: EnrollmentStore{DataFile: config.DataFile, BankFile: config.BankFile, BankID: bankID}, Provider: "api",
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.banks[bankID], err = s.loadConfiguredBank(bankID)
	if err == nil {
		_, err = s.rebuildGlobalBankLocked()
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	result["bank"] = s.summarizedBankLocked(bankID)
	result["unified"] = s.summarizedUnifiedBankLocked()
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) summarizedBankLocked(bankID string) map[string]any {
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

func (s *Server) allBankSummariesLocked() map[string]any {
	summaries := make(map[string]any, len(s.configOrder))
	for _, bankID := range s.configOrder {
		summaries[bankID] = s.summarizedBankLocked(bankID)
	}
	return summaries
}

func (s *Server) summarizedUnifiedBankLocked() map[string]any {
	if s.unifiedBank != nil && len(objectSlice(s.unifiedBank["models"])) > 0 {
		families := make(map[string][]map[string]any)
		familyOrder := make([]string, 0)
		responseCount := 0
		for _, model := range objectSlice(s.unifiedBank["models"]) {
			familyID := stringValue(model["family"])
			if familyID == "" {
				familyID = "models"
			}
			if _, ok := families[familyID]; !ok {
				familyOrder = append(familyOrder, familyID)
			}
			families[familyID] = append(families[familyID], model)
			responseCount += intValue(model["response_count"])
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
			"id": "unified", "label": "全部指纹", "model_count": len(objectSlice(s.unifiedBank["models"])),
			"response_count": responseCount, "family_count": len(families), "families": familySummaries,
		}
	}
	activeIDs := make([]string, 0)
	for _, bankID := range s.configOrder {
		bank := s.banks[bankID]
		if bank != nil && len(objectSlice(bank["models"])) > 0 {
			activeIDs = append(activeIDs, bankID)
		}
	}
	sort.Strings(activeIDs)
	modelCount, responseCount := 0, 0
	families := make([]any, 0, len(activeIDs))
	for _, bankID := range activeIDs {
		summary := s.summarizedBankLocked(bankID)
		modelCount += intValue(summary["model_count"])
		responseCount += intValue(summary["response_count"])
		families = append(families, map[string]any{"id": bankID, "label": summary["label"], "model_count": summary["model_count"]})
	}
	return map[string]any{
		"id": "unified", "label": "全部指纹", "model_count": modelCount, "response_count": responseCount,
		"family_count": len(activeIDs), "families": families,
	}
}

func decodePayload(r *http.Request) (map[string]any, error) {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 16<<20))
	decoder.UseNumber()
	payload := make(map[string]any)
	if err := decoder.Decode(&payload); err != nil {
		if errors.Is(err, io.EOF) {
			return payload, nil
		}
		return nil, fmt.Errorf("请求 JSON 无效：%w", err)
	}
	return payload, nil
}

func analysisOptions(payload map[string]any) (AnalysisOptions, error) {
	options := AnalysisOptions{OperatingPoint: stringValue(payload["operating_point"])}
	if options.OperatingPoint == "" {
		options.OperatingPoint = "default"
	}
	var err error
	if options.TauAbs, err = requestOptionalFloat(payload["tau_abs"]); err != nil {
		return options, err
	}
	if options.DomRival, err = requestOptionalFloat(payload["dom_rival"]); err != nil {
		return options, err
	}
	options.DomU, err = requestOptionalFloat(payload["dom_u"])
	return options, err
}

func requestedTemperature(payload map[string]any) (*float64, error) {
	return requestOptionalFloat(payload["temperature"])
}

func requestOptionalFloat(value any) (*float64, error) {
	if value == nil || value == "" {
		return nil, nil
	}
	var result float64
	switch number := value.(type) {
	case json.Number:
		parsed, err := number.Float64()
		if err != nil {
			return nil, errors.New("数值参数格式无效")
		}
		result = parsed
	case float64:
		result = number
	case string:
		if _, err := fmt.Sscan(number, &result); err != nil {
			return nil, errors.New("数值参数格式无效")
		}
	default:
		return nil, errors.New("数值参数格式无效")
	}
	return &result, nil
}

func requestedConcurrency(payload map[string]any, fallback int) (int, error) {
	value := payload["concurrency"]
	if value == nil || value == "" {
		return fallback, nil
	}
	var parsed int
	switch number := value.(type) {
	case json.Number:
		integer, err := number.Int64()
		if err != nil {
			return 0, errors.New("并发数必须为正整数")
		}
		parsed = int(integer)
	case string:
		if _, err := fmt.Sscan(number, &parsed); err != nil {
			return 0, errors.New("并发数必须为正整数")
		}
	default:
		return 0, errors.New("并发数必须为正整数")
	}
	if parsed < 1 {
		return 0, errors.New("并发数不能小于 1")
	}
	return parsed, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": err.Error()})
}
