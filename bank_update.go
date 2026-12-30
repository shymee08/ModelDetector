package modeldetector

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed data/manifest.json
var bundledManifest []byte

// Use the repository ID so that a GitHub account rename never requires
// forwarding credentials to a redirect target.
const bankEndpoint = "https://api.github.com/repositories/1517440752/contents/"

type bankUpdates struct {
	current     BankManifest
	source      string
	auto        bool
	checking    bool
	lastChecked string
	lastError   string
	download    func(context.Context, string, int) ([]byte, error)
}

func githubDownload(ctx context.Context, name string, limit int) ([]byte, error) {
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	if token == "" {
		out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com").Output()
		if err == nil {
			token = strings.TrimSpace(string(out))
		}
	}
	if token == "" {
		return nil, errors.New("请先运行 gh auth login，或设置只读 GH_TOKEN")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, bankEndpoint+name+"?ref=fingerprints", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("连接 GitHub 失败，请检查网络")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub 返回 HTTP %d，请检查仓库访问权限", resp.StatusCode)
	}
	return readBounded(resp.Body, limit)
}

// Store an immutable release as one atomic file. The envelope preserves the
// original bytes (including whitespace) for checksum verification on restart.
type cachedBank struct {
	Manifest BankManifest `json:"manifest"`
	Data     []byte       `json:"data"`
}

func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func (s *Server) cachePath(version int) string {
	return filepath.Join(s.project, "data", ".updates", strconv.Itoa(version)+".json")
}

func (s *Server) cachedVersions() []int {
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

func (s *Server) useLocalBank(bank map[string]any) {
	s.unifiedBank = bank
	s.updates.source = "local"
	s.updates.current = BankManifest{}
	s.updates.lastError = ""
}

// The published data is read-only. A local rebuild (or a pre-upgrade
// modification to the original snapshot) always takes precedence.
func (s *Server) loadInferenceBank(baseline string) error {
	u := &s.updates
	u.download = githubDownload
	u.auto = os.Getenv("MODELDETECTOR_AUTO_UPDATE") != "0"
	if err := json.Unmarshal(bundledManifest, &u.current); err != nil {
		return err
	}
	u.source = "bundled"
	raw, err := readBankFile(s.localBankFile(), maxBankSize)
	if errors.Is(err, os.ErrNotExist) {
		raw, err = readBankFile(baseline, maxBankSize)
		if err == nil && fmt.Sprintf("%x", sha256.Sum256(raw)) == u.current.SHA256 {
			s.unifiedBank, err = u.current.verify(raw)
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
		data, err := readBankFile(s.cachePath(v), maxBankSize*2)
		var cached cachedBank
		if err != nil || json.Unmarshal(data, &cached) != nil || cached.Manifest.Version != v {
			continue
		}
		if bank, err := cached.Manifest.verify(cached.Data); err == nil {
			s.unifiedBank = bank
			u.current, u.source = cached.Manifest, "cache"
			break
		}
	}
	return nil
}

func (s *Server) downloadRelease(ctx context.Context, current BankManifest) error {
	download := s.updates.download
	raw, err := download(ctx, "manifest.json", 16<<10)
	if err != nil {
		return err
	}
	var next BankManifest
	if err := json.Unmarshal(raw, &next); err != nil {
		return errors.New("无法解析指纹库版本清单")
	}
	if err := next.validate(); err != nil {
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
	bank, err := next.verify(data)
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
	if err := atomicWrite(s.cachePath(next.Version), encoded); err != nil {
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

func (s *Server) CheckBankUpdate(ctx context.Context) error {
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

func (s *Server) StartBankUpdates(ctx context.Context) {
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

func (s *Server) BankStatus() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u := s.updates
	models := make([]map[string]any, 0)
	for _, m := range objectSlice(s.unifiedBank["models"]) {
		models = append(models, map[string]any{"id": m["id"], "family": m["family"]})
	}
	return map[string]any{
		"version": u.current.Version, "source": u.source, "auto_update": u.auto && u.source != "local",
		"checking": u.checking, "last_checked": u.lastChecked, "error": u.lastError,
		"models": models, "unified": s.summarizedUnifiedBankLocked(),
	}
}

func (s *Server) handleBankUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "需要同源 JSON 请求", http.StatusForbidden)
			return
		}
		_ = s.CheckBankUpdate(r.Context())
	}
	writeJSON(w, http.StatusOK, s.BankStatus())
}

// Local static mode serves the active snapshot at the same relative URL used
// by a standalone site. No GitHub credentials enter the browser.
func StaticHandler(ctx context.Context, root string) (http.Handler, error) {
	files := http.FileServer(http.Dir(root))
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	s := &Server{project: filepath.Dir(abs)}
	if err := s.loadInferenceBank(filepath.Join(abs, "data", "unified_bank.json")); err != nil {
		return nil, err
	}
	if s.unifiedBank == nil {
		return files, nil
	}
	s.StartBankUpdates(ctx)
	mux := http.NewServeMux()
	mux.Handle("/", files)
	mux.HandleFunc("GET /data/unified_bank.json", s.serveActiveBank)
	return mux, nil
}

func (s *Server) serveActiveBank(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	bank := s.unifiedBank
	version := s.updates.current.Version
	s.mu.RUnlock()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Bank-Version", strconv.Itoa(version))
	if r.Method != http.MethodHead {
		writeJSON(w, http.StatusOK, bank)
	}
}
