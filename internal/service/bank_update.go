package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	modeldetector "modeldetector"
	"modeldetector/internal/infra"
	"modeldetector/internal/model"
)

type BankManifest = model.BankManifest

var bundledManifest = modeldetector.BundledManifest

type bankUpdates struct {
	current     BankManifest
	source      string
	auto        bool
	checking    bool
	lastChecked string
	lastError   string
	download    func(context.Context, string, int) ([]byte, error)
}

// Store an immutable release as one atomic file. The envelope preserves the
// original bytes (including whitespace) for checksum verification on restart.
type cachedBank struct {
	Manifest BankManifest `json:"manifest"`
	Data     []byte       `json:"data"`
}

func (s *Manager) cachePath(version int) string {
	return filepath.Join(s.project, "data", ".updates", strconv.Itoa(version)+".json")
}

func (s *Manager) cachedVersions() []int {
	entries, _ := os.ReadDir(filepath.Dir(s.cachePath(0)))
	var versions []int
	for _, entry := range entries {
		id, err := strconv.Atoi(strings.TrimSuffix(entry.Name(), ".json"))
		if err == nil && id > 0 && entry.Name() == strconv.Itoa(id)+".json" {
			versions = append(versions, id)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(versions)))
	return versions
}

func (s *Manager) useLocalBank(bank map[string]any) {
	s.unifiedBank = bank
	s.updates.source = "local"
	s.updates.current = BankManifest{}
	s.updates.lastError = ""
}

// The published data is read-only. A local rebuild (or a pre-upgrade
// modification to the original snapshot) always takes precedence.
func (s *Manager) loadInferenceBank(baseline string) error {
	u := &s.updates
	u.download = infra.GitHubDownload
	u.auto = os.Getenv("MODELDETECTOR_AUTO_UPDATE") != "0"
	if err := json.Unmarshal(bundledManifest, &u.current); err != nil {
		return err
	}
	u.source = "bundled"
	raw, err := infra.ReadBankFile(s.localBankFile(), infra.MaxBankSize)
	if errors.Is(err, os.ErrNotExist) {
		raw, err = infra.ReadBankFile(baseline, infra.MaxBankSize)
		if err == nil && fmt.Sprintf("%x", sha256.Sum256(raw)) == u.current.SHA256 {
			s.unifiedBank, err = infra.VerifyBank(u.current, raw)
			if err != nil {
				return err
			}
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && s.unifiedBank == nil {
		var bank map[string]any
		if err := json.Unmarshal(raw, &bank); err != nil {
			return err
		}
		if bank["v6_portable"] == nil {
			return errors.New("本地统一指纹库缺少 v6_portable")
		}
		s.useLocalBank(bank)
		return nil
	}
	for _, v := range s.cachedVersions() {
		if v < u.current.Version || (v == u.current.Version && s.unifiedBank != nil) {
			break
		}
		data, err := infra.ReadBankFile(s.cachePath(v), infra.MaxBankSize*2)
		var cached cachedBank
		if err != nil || json.Unmarshal(data, &cached) != nil || cached.Manifest.Version != v {
			continue
		}
		if bank, err := infra.VerifyBank(cached.Manifest, cached.Data); err == nil {
			s.unifiedBank = bank
			u.current, u.source = cached.Manifest, "cache"
			break
		}
	}
	return nil
}

func (s *Manager) downloadRelease(ctx context.Context, current BankManifest) error {
	download := s.updates.download
	raw, err := download(ctx, "manifest.json", 16<<10)
	if err != nil {
		return err
	}
	var next BankManifest
	if err := json.Unmarshal(raw, &next); err != nil {
		return errors.New("无法解析指纹库版本清单")
	}
	if err := next.Validate(); err != nil {
		return err
	}
	if next == current {
		return nil
	}
	if next.Version <= current.Version {
		return errors.New("拒绝回退或替换同版本指纹库")
	}
	data, err := download(ctx, "unified_bank.json", next.Size)
	if err != nil {
		return err
	}
	bank, err := infra.VerifyBank(next, data)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(cachedBank{Manifest: next, Data: data})
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Enrollment may have completed while the network request was in flight.
	if s.updates.source == "local" {
		return nil
	}
	if err := infra.AtomicWrite(s.cachePath(next.Version), encoded); err != nil {
		return errors.New("无法保存指纹库缓存，请检查磁盘空间和目录权限")
	}
	s.unifiedBank = bank
	s.updates.current, s.updates.source = next, "cache"
	// Keep the previous working release for recovery. Only prune older
	// versioned files in the dedicated cache, never user training data.
	for _, v := range s.cachedVersions() {
		if v < current.Version {
			_ = os.Remove(s.cachePath(v))
		}
	}
	return nil
}

func (s *Manager) CheckBankUpdate(ctx context.Context) error {
	s.mu.Lock()
	u := &s.updates
	if u.source == "local" || u.checking {
		s.mu.Unlock()
		return nil
	}
	u.checking = true
	current := u.current
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	err := s.downloadRelease(ctx, current)
	s.mu.Lock()
	defer s.mu.Unlock()
	u.checking = false
	u.lastChecked = time.Now().UTC().Format(time.RFC3339)
	u.lastError = ""
	if err != nil {
		u.lastError = err.Error()
	}
	return err
}

func (s *Manager) StartBankUpdates(ctx context.Context) {
	s.mu.RLock()
	enabled := s.updates.auto && s.updates.source != "local"
	s.mu.RUnlock()
	if !enabled {
		return
	}
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			if err := s.CheckBankUpdate(ctx); err != nil {
				log.Printf("指纹库更新失败，继续使用当前版本：%v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Manager) BankStatus() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u := s.updates
	models := make([]map[string]any, 0)
	for _, m := range model.ObjectSlice(s.unifiedBank["models"]) {
		models = append(models, map[string]any{"id": m["id"], "family": m["family"]})
	}
	return map[string]any{
		"version": u.current.Version, "source": u.source, "auto_update": u.auto && u.source != "local",
		"checking": u.checking, "last_checked": u.lastChecked, "error": u.lastError,
		"models": models, "unified": s.summarizedUnifiedBankLocked(),
	}
}
