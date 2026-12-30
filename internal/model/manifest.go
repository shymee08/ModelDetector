package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"
)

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

func (m BankManifest) Validate() error {
	digest, err := hex.DecodeString(m.SHA256)
	if err != nil || len(digest) != sha256.Size || m.Format != 1 || m.Version < 1 || m.Version > 2147483647 ||
		m.Size < 1 || m.Size > MaxBankSize || m.ModelCount < 2 || m.ModelCount > 1024 {
		return errors.New("指纹库版本清单无效或不兼容")
	}
	if _, err := time.Parse(time.RFC3339, m.BuiltAt); err != nil {
		return errors.New("无效的指纹库构建时间")
	}
	return nil
}
