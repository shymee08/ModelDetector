package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"modeldetector/internal/engine"
	"modeldetector/internal/infra"
	"modeldetector/internal/model"
	"modeldetector/internal/service"
)

// Server exposes the HTTP routes and HTML pages on top of the service layer.
type Server struct {
	manager *service.Manager
	index   *template.Template
	mux     *http.ServeMux
}

func NewServer(project string) (*Server, error) {
	manager, err := service.NewManager(project)
	if err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(manager.ProjectDir())
	if err != nil {
		return nil, err
	}
	functions := template.FuncMap{
		"json": func(value any) (template.JS, error) {
			data, err := json.Marshal(value)
			return template.JS(data), err
		},
	}
	index, err := template.New("index.html").Funcs(functions).ParseFiles(filepath.Join(absolute, "templates", "index.html"))
	if err != nil {
		return nil, fmt.Errorf("加载页面模板：%w", err)
	}
	server := &Server{manager: manager, index: index}
	server.routes()
	return server, nil
}

func (s *Server) routes() {
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("GET /static/data/unified_bank.json", s.serveActiveBank)
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.Dir(filepath.Join(s.manager.ProjectDir(), "static")))))
	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /api/challenges", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"challenges": engine.GenerateChallenges(3)})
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

func (s *Server) StartBankUpdates(ctx context.Context) { s.manager.StartBankUpdates(ctx) }

func (s *Server) handleIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.index.ExecuteTemplate(w, "index.html", s.manager.IndexData())
}

func (s *Server) handleAnalyze(w http.ResponseWriter, r *http.Request) {
	payload, err := decodePayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	options, err := analysisOptions(payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	result, err := s.manager.Analyze(model.ObjectSlice(payload["outputs"]), options)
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
	bank, summary := s.manager.UnifiedSnapshot()
	result, err := service.TestAutomatic(r.Context(), service.AutomaticTestRequest{
		BaseURL: strings.TrimSpace(model.StringValue(payload["base_url"])), APIKey: model.StringValue(payload["api_key"]),
		APIModel: strings.TrimSpace(model.StringValue(payload["api_model"])), Temperature: temperature,
		Bank: bank, APIFormat: service.APIFormatAuto, Concurrency: concurrency,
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
			text, err = infra.RequestCompletion(r.Context(), infra.CompletionRequest{
				BaseURL: strings.TrimSpace(model.StringValue(payload["base_url"])), APIKey: model.StringValue(payload["api_key"]),
				APIModel: strings.TrimSpace(model.StringValue(payload["api_model"])), Prompt: model.StringValue(payload["prompt"]),
				Temperature: temperature, APIFormat: infra.APIFormatAuto,
			})
			if err == nil {
				expectedCount := model.IntValue(payload["expected_count"])
				parsed := len(engine.ParseNumbers(text))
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

func (s *Server) handleBankUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "需要同源 JSON 请求", http.StatusForbidden)
			return
		}
		_ = s.manager.CheckBankUpdate(r.Context())
	}
	writeJSON(w, http.StatusOK, s.manager.BankStatus())
}

func (s *Server) serveActiveBank(w http.ResponseWriter, r *http.Request) {
	bank, version := s.manager.ActiveBank()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Bank-Version", strconv.Itoa(version))
	if r.Method != http.MethodHead {
		writeJSON(w, http.StatusOK, bank)
	}
}

func (s *Server) handleGetBank(w http.ResponseWriter, r *http.Request) {
	summary, err := s.manager.BankByID(r.URL.Query().Get("bank_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleGetBanks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.manager.BankSummaries())
}

func (s *Server) handleCreateBank(w http.ResponseWriter, r *http.Request) {
	payload, err := decodePayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	result, status, err := s.manager.CreateBank(model.StringValue(payload["label"]))
	if err != nil {
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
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
	bankID := model.StringValue(payload["bank_id"])
	if bankID == "" {
		bankID = r.URL.Query().Get("bank_id")
	}
	result, err := s.manager.RunAutomaticEnrollment(
		r.Context(), bankID,
		model.StringValue(payload["base_url"]), model.StringValue(payload["api_key"]),
		model.StringValue(payload["api_model"]), model.StringValue(payload["model_label"]),
		temperature, model.IntValue(payload["sample_count"]),
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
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

func analysisOptions(payload map[string]any) (model.AnalysisOptions, error) {
	options := model.AnalysisOptions{OperatingPoint: model.StringValue(payload["operating_point"])}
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
	if err == nil {
		err = errors.New("未知错误")
	}
	writeJSON(w, status, map[string]any{"error": err.Error()})
}
