package infra

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"modeldetector/internal/engine"
	bankmodel "modeldetector/internal/model"
	model "modeldetector/internal/model"
	"net/http"
	"os"
	"os/exec"
	"strings"
)

type BankManifest = bankmodel.BankManifest

const MaxBankSize = model.MaxBankSize

// Use the repository ID so that a GitHub account rename never requires
// forwarding credentials to a redirect target.
const bankEndpoint = "https://api.github.com/repositories/1517440752/contents/"

func GitHubDownload(ctx context.Context, name string, limit int) ([]byte, error) {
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
	return ReadBounded(resp.Body, limit)
}

func NewBankManifest(path string, version int) (BankManifest, error) {
	raw, err := ReadBankFile(path, MaxBankSize)
	if err != nil {
		return BankManifest{}, err
	}
	var header struct {
		BuiltAt string     `json:"built_at"`
		Models  []struct{} `json:"models"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return BankManifest{}, err
	}
	m := BankManifest{Format: 1, Version: version, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Size: len(raw), ModelCount: len(header.Models), BuiltAt: header.BuiltAt}
	_, err = VerifyBank(m, raw)
	return m, err
}

// Do a real decode and score before switching. Correct checksums alone do not
// guarantee that a newly trained bank is usable by this version of the scorer.
func VerifyBank(m BankManifest, raw []byte) (bank map[string]any, err error) {
	if err = m.Validate(); err != nil {
		return nil, err
	}
	if len(raw) != m.Size || fmt.Sprintf("%x", sha256.Sum256(raw)) != m.SHA256 {
		return nil, errors.New("指纹库文件大小或 SHA-256 校验失败")
	}
	if err = json.Unmarshal(raw, &bank); err != nil {
		return nil, errors.New("无法解析指纹库")
	}
	p := bankmodel.AsMapDefault(bank["v6_portable"])
	models, _ := bank["models"].([]any)
	sources, _ := p["present_sources"].([]any)
	if bank["schema"] != "absolute-dominance-v6-bank" || bank["built_at"] != m.BuiltAt ||
		p["schema"] != "absolute_dominance_v6.portable.1" || p["M"] != float64(m.ModelCount) ||
		len(models) != m.ModelCount || len(sources) != len(models) {
		return nil, errors.New("指纹库格式或模型数量不匹配")
	}
	seen := make(map[string]bool)
	for i, model := range models {
		id, _ := bankmodel.AsMapDefault(model)["id"].(string)
		counts, _ := bankmodel.AsMapDefault(model)["counts"].([]any)
		if strings.TrimSpace(id) == "" || seen[id] || sources[i] != id || len(counts) != engine.Dimension {
			return nil, errors.New("指纹库模型列表与推理参数不一致")
		}
		seen[id] = true
	}
	// The numerical routines assume consistent matrix dimensions.
	defer func() {
		if recover() != nil {
			bank, err = nil, errors.New("指纹库推理参数无效")
		}
	}()
	decoded, err := engine.DecodePortableBank(p)
	if err != nil {
		return nil, errors.New("指纹库推理参数无法解码")
	}
	sample := make([]int, 100)
	for i := range sample {
		sample[i] = 1 + i*37%engine.Dimension
	}
	score, err := engine.ScoreV6PortablePacket([][]int{sample, sample, sample}, decoded, engine.AcceptTauAbs, engine.AcceptDomRival, engine.AcceptDomU)
	if err != nil {
		return nil, errors.New("指纹库试算失败")
	}
	if _, err := json.Marshal(score["known_probabilities"]); err != nil {
		return nil, errors.New("指纹库试算产生无效概率")
	}
	return bank, nil
}
