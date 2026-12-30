package modeldetector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func bankFixture(t *testing.T) (*Server, []byte) {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"data/unified_bank.json", "templates/index.html"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := atomicWrite(filepath.Join(root, name), raw); err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewServer(root)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("data/unified_bank.json")
	if err != nil {
		t.Fatal(err)
	}
	return s, raw
}

func releaseFixture(s *Server, raw []byte) (BankManifest, []byte) {
	m := s.updates.current
	data := bytes.Replace(raw, []byte(m.BuiltAt), []byte("2031-02-03T04:05:06Z"), 1)
	m.Version++
	m.BuiltAt = "2031-02-03T04:05:06Z"
	m.Size = len(data)
	m.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	return m, data
}

// Set MODELDETECTOR_TEST_GITHUB=1 to exercise the private repository manually.
// Start from version zero in a temp directory, even when the current release
// is identical to the bundled snapshot.
func TestLiveBankDownload(t *testing.T) {
	if os.Getenv("MODELDETECTOR_TEST_GITHUB") != "1" {
		t.Skip("requires private repository access")
	}
	s, _ := bankFixture(t)
	s.updates.current = BankManifest{}
	if err := s.CheckBankUpdate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.updates.source != "cache" || s.updates.current.Version < 1 {
		t.Fatal("expected cached release")
	}
	t.Logf("Downloaded and verified v%d, %d models", s.updates.current.Version, s.updates.current.ModelCount)
}

func TestBankRelease(t *testing.T) {
	current, err := NewBankManifest("data/unified_bank.json", 1)
	if err != nil {
		t.Fatal(err)
	}
	var bundled BankManifest
	if err := json.Unmarshal(bundledManifest, &bundled); err != nil || bundled != current {
		t.Fatal("bundled manifest out of sync")
	}
	for _, path := range []string{"static/data/unified_bank.json", "codex-plugin/modeldetector-guard/assets/unified_bank.json"} {
		data, err := os.ReadFile(path)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != bundled.SHA256 {
			t.Fatal("offline snapshot mismatch", path)
		}
	}
	if _, err := readBounded(strings.NewReader("too large"), 3); err == nil {
		t.Fatal("missing size limit")
	}
}

func TestBankUpgradeAndRestart(t *testing.T) {
	t.Setenv("MODELDETECTOR_AUTO_UPDATE", "0")
	s, raw := bankFixture(t)
	next, data := releaseFixture(s, raw)
	calls := 0
	s.updates.download = func(_ context.Context, name string, limit int) ([]byte, error) {
		calls++
		switch name {
		case "manifest.json":
			return json.Marshal(next)
		case "unified_bank.json":
			if limit != len(data) {
				t.Fatal("missing size bound")
			}
			return data, nil
		}
		t.Fatal(name)
		return nil, nil
	}
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/bank/update", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		s.Handler().ServeHTTP(w, req)
		var result struct {
			Version int
			Source  string
			Models  []struct{}
			Error   string
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Version != next.Version || result.Source != "cache" || len(result.Models) != next.ModelCount || result.Error != "" {
			t.Fatal(w.Body.String())
		}
	}
	if calls != 3 {
		t.Fatal("same version triggered redownload")
	}
	if err := atomicWrite(s.cachePath(next.Version+1), []byte("partial write")); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewServer(s.project)
	if err != nil || restarted.updates.current != next || restarted.unifiedBank["built_at"] != next.BuiltAt {
		t.Fatal("expected cached release", err)
	}
	h, err := StaticHandler(context.Background(), filepath.Join(s.project, "static"))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/data/unified_bank.json", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), next.BuiltAt) {
		t.Fatal("static server did not serve cached bank")
	}
	if err := atomicWrite(s.cachePath(next.Version), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	fallback, err := NewServer(s.project)
	if err != nil || fallback.updates.source != "bundled" {
		t.Fatal("no fallback", err)
	}
}

func TestBankUpdateFailures(t *testing.T) {
	s, raw := bankFixture(t)
	next, data := releaseFixture(s, raw)
	before := s.updates.current
	for _, test := range []string{"offline", "invalid", "too large", "same version", "rollback", "checksum", "truncated", "wrong schema", "bad weights", "write failure"} {
		t.Run(test, func(t *testing.T) {
			m, body := next, data
			switch test {
			case "too large":
				m.Size = maxBankSize + 1
			case "same version":
				m.Version = before.Version
			case "rollback":
				m.Version = before.Version - 1
			case "checksum":
				m.SHA256 = strings.Repeat("0", 64)
			case "truncated":
				body = body[:len(body)-1]
			case "wrong schema", "bad weights":
				key := "absolute-dominance-v6-bank"
				if test == "bad weights" {
					key = "ar_b0"
				}
				body = bytes.Replace(data, []byte(key), bytes.Repeat([]byte("x"), len(key)), 1)
				m.SHA256 = fmt.Sprintf("%x", sha256.Sum256(body))
			case "write failure":
				if err := os.WriteFile(filepath.Dir(s.cachePath(m.Version)), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			s.updates.download = func(_ context.Context, name string, limit int) ([]byte, error) {
				if test == "offline" {
					return nil, errors.New("offline")
				}
				if test == "invalid" {
					return []byte("not JSON"), nil
				}
				if name == "manifest.json" {
					return json.Marshal(m)
				}
				return body, nil
			}
			if err := s.CheckBankUpdate(context.Background()); err == nil || s.updates.current != before || s.unifiedBank["built_at"] != before.BuiltAt || s.updates.lastError == "" {
				t.Fatal("failed update changed active data or did not report an error", err)
			}
		})
	}
}

func TestBankBackgroundCheckAndLocalPriority(t *testing.T) {
	t.Setenv("MODELDETECTOR_AUTO_UPDATE", "1")
	s, raw := bankFixture(t)
	next, data := releaseFixture(s, raw)
	entered, release := make(chan struct{}), make(chan struct{})
	s.updates.download = func(ctx context.Context, name string, limit int) ([]byte, error) {
		if name == "manifest.json" {
			return json.Marshal(next)
		}
		close(entered)
		select {
		case <-release:
			return data, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.StartBankUpdates(ctx)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("automatic check never ran")
	}
	if err := s.CheckBankUpdate(ctx); err != nil {
		t.Fatal(err)
	}
	if s.BankStatus()["checking"] != true {
		t.Fatal("status should remain available during download")
	}
	s.mu.Lock()
	s.useLocalBank(s.unifiedBank)
	s.mu.Unlock()
	close(release)
	for s.BankStatus()["checking"] == true && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if ctx.Err() != nil || s.updates.source != "local" || len(s.cachedVersions()) != 0 {
		t.Fatal("in-flight download won over local data")
	}
	if err := atomicWrite(s.localBankFile(), raw); err != nil {
		t.Fatal(err)
	}
	local, err := NewServer(s.project)
	if err != nil || local.BankStatus()["auto_update"] != false || local.updates.source != "local" {
		t.Fatal("local data not protected", err)
	}
	local.updates.download = func(context.Context, string, int) ([]byte, error) {
		t.Fatal("local builds must not update")
		return nil, nil
	}
	if err := local.CheckBankUpdate(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateTrainingCopy(t *testing.T) {
	s, _ := bankFixture(t)
	old := s.configs["gpt"].DataFile
	if err := os.WriteFile(old, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err := s.prepareTrainingLocked("gpt")
	if err != nil || filepath.Dir(config.DataFile) != filepath.Dir(s.localBankFile()) {
		t.Fatal("training should use a private copy", err)
	}
	if err := os.WriteFile(config.DataFile, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err = s.prepareTrainingLocked("gpt")
	if err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(old)
	edited, _ := os.ReadFile(config.DataFile)
	if string(original) != "original" || string(edited) != "edited" {
		t.Fatal("training copy overwritten")
	}
}
