package handler

import (
	"context"
	"net/http"
	"path/filepath"

	"modeldetector/internal/service"
)

// StaticHandler serves the standalone static site and its active bank snapshot.
// No GitHub credentials enter the browser.
func StaticHandler(ctx context.Context, root string) (http.Handler, error) {
	files := http.FileServer(http.Dir(root))
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	manager, err := service.NewSnapshotManager(filepath.Dir(abs), filepath.Join(abs, "data", "unified_bank.json"))
	if err != nil {
		return nil, err
	}
	bank, _ := manager.ActiveBank()
	if bank == nil {
		return files, nil
	}
	manager.StartBankUpdates(ctx)
	s := &Server{manager: manager}
	mux := http.NewServeMux()
	mux.Handle("/", files)
	mux.HandleFunc("GET /data/unified_bank.json", s.serveActiveBank)
	return mux, nil
}
