package modeldetector

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const maxBankSize = 32 << 20

// BankManifest is the only metadata shared by the publisher and all clients.
// Version is the release sequence, independent of build dates and program tags.
type BankManifest struct {
	Format     int    `json:"format"`
	Version    int    `json:"version"`
	SHA256     string `json:"sha256"`
	Size       int    `json:"size"`
	ModelCount int    `json:"model_count"`
	BuiltAt    string `json:"built_at"`
}

func (m BankManifest) validate() error {
	digest, err := hex.DecodeString(m.SHA256)
	if err != nil || len(digest) != sha256.Size || m.Format != 1 || m.Version < 1 || m.Version > 2147483647 ||
		m.Size < 1 || m.Size > maxBankSize || m.ModelCount < 2 || m.ModelCount > 1024 {
		return errors.New("指纹库版本清单无效或不兼容")
	}
	if _, err := time.Parse(time.RFC3339, m.BuiltAt); err != nil {
		return errors.New("无效的指纹库构建时间")
	}
	return nil
}

func readBounded(r io.Reader, limit int) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(raw) > limit {
		return nil, errors.New("指纹库文件超过大小限制")
	}
	return raw, err
}

func readBankFile(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readBounded(f, limit)
}

func NewBankManifest(path string, version int) (BankManifest, error) {
	raw, err := readBankFile(path, maxBankSize)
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
	_, err = m.verify(raw)
	return m, err
}

// Do a real decode and score before switching. Correct checksums alone do not
// guarantee that a newly trained bank is usable by this version of the scorer.
func (m BankManifest) verify(raw []byte) (bank map[string]any, err error) {
	if err = m.validate(); err != nil {
		return nil, err
	}
	if len(raw) != m.Size || fmt.Sprintf("%x", sha256.Sum256(raw)) != m.SHA256 {
		return nil, errors.New("指纹库文件大小或 SHA-256 校验失败")
	}
	if err = json.Unmarshal(raw, &bank); err != nil {
		return nil, errors.New("无法解析指纹库")
	}
	p := asMapDefault(bank["v6_portable"])
	models, _ := bank["models"].([]any)
	sources, _ := p["present_sources"].([]any)
	if bank["schema"] != "absolute-dominance-v6-bank" || bank["built_at"] != m.BuiltAt ||
		p["schema"] != "absolute_dominance_v6.portable.1" || p["M"] != float64(m.ModelCount) ||
		len(models) != m.ModelCount || len(sources) != len(models) {
		return nil, errors.New("指纹库格式或模型数量不匹配")
	}
	seen := make(map[string]bool)
	for i, model := range models {
		id, _ := asMapDefault(model)["id"].(string)
		counts, _ := asMapDefault(model)["counts"].([]any)
		if strings.TrimSpace(id) == "" || seen[id] || sources[i] != id || len(counts) != Dimension {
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
	decoded, err := DecodePortableBank(p)
	if err != nil {
		return nil, errors.New("指纹库推理参数无法解码")
	}
	sample := make([]int, 100)
	for i := range sample {
		sample[i] = 1 + i*37%Dimension
	}
	score, err := ScoreV6PortablePacket([][]int{sample, sample, sample}, decoded, AcceptTauAbs, AcceptDomRival, AcceptDomU)
	if err != nil {
		return nil, errors.New("指纹库试算失败")
	}
	if _, err := json.Marshal(score["known_probabilities"]); err != nil {
		return nil, errors.New("指纹库试算产生无效概率")
	}
	return bank, nil
}
