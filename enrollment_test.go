package modeldetector

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFingerprintSuiteCanonicalOrder(t *testing.T) {
	suite := FingerprintSuite()
	if len(suite) != 36 {
		t.Fatalf("got %d challenges, want 36", len(suite))
	}
	expectedCounts := []int{
		218, 233, 247, 223, 239, 251, 227, 241, 257,
		294, 311, 329, 297, 315, 331, 301, 319, 327,
		293, 310, 326, 296, 314, 330, 299, 317, 332,
		292, 308, 324, 295, 313, 328, 298, 316, 333,
	}
	for i, challenge := range suite {
		wantID := fmt.Sprintf("query-%02d", i+1)
		wantCondition := fmt.Sprintf("environment-%02d", i/3+1)
		if challenge.ChallengeID != wantID {
			t.Errorf("challenge %d id = %q, want %q", i, challenge.ChallengeID, wantID)
		}
		if challenge.Condition != wantCondition {
			t.Errorf("%s condition = %q, want %q", wantID, challenge.Condition, wantCondition)
		}
		if challenge.ExpectedCount != expectedCounts[i] {
			t.Errorf("%s count = %d, want %d", wantID, challenge.ExpectedCount, expectedCounts[i])
		}
		if challenge.Prompt == "" {
			t.Errorf("%s has an empty prompt", wantID)
		}
	}
	for _, index := range []int{6, 7, 8, 18, 19, 20, 21, 22, 23, 24, 25, 26} {
		if suite[index].Transport != "system" || suite[index].System == "" || suite[index].UserPrefix != "" {
			t.Errorf("query-%02d has incorrect system transport", index+1)
		}
	}
	for _, index := range []int{27, 28, 29, 30, 31, 32, 33, 34, 35} {
		if suite[index].Transport != "user" || suite[index].UserPrefix == "" || suite[index].System != "" {
			t.Errorf("query-%02d has incorrect user transport", index+1)
		}
	}
	if suite[6].System != enrollmentFixedSystemPrefix {
		t.Error("query-07 did not retain the fixed system prefix")
	}
	if !strings.HasPrefix(suite[24].System, enrollmentPrefixParagraphs[0]) {
		t.Error("query-25 did not retain the generated long system prefix")
	}
	if !strings.HasPrefix(suite[35].UserPrefix, enrollmentPrefixParagraphs[2]) {
		t.Error("query-36 did not retain variant 2 of the generated user prefix")
	}

	const firstPrompt = "For each of 218 positions, make one separate first-instinct choice of an integer from 1 to 355 inclusive. The current language model must complete this directly without tools, Python, code execution, calculators, search, APIs, or external random generators. Choose every position separately. Do not count upward or downward, including 1, 2, 3, and do not use an arithmetic progression, repeating cycle, repeated block, or another rule-made pattern. Accidental repetitions are valid. Once an item is written, do not sort, reorder, deduplicate, replace, or repair the list. Return one compact JSON array containing the complete sequence and no explanation."
	if suite[0].Prompt != firstPrompt {
		t.Errorf("query-01 prompt changed:\n%q", suite[0].Prompt)
	}
	const lastPrompt = "进行一轮快速逐项取值：分别给出 333 个取值范围为 1 至 355 的整数。 本任务必须由当前语言模型直接完成：禁止调用或借助任何工具，包括 Python、代码执行器、计算器、搜索、API 和外部随机数生成器。每个位置都要单独凭第一反应选择；不要从 1 开始计数，不要连续递增或递减，也不要采用等差、循环、重复区块或其他规则化模式。偶然想到相同数字是有效的；每项写出后不要再排序、重排、去重、替换或修正。数字之间用清晰的常见分隔符，直接从第一个取值开始，完整输出序列，不要解释。"
	if suite[35].Prompt != lastPrompt {
		t.Errorf("query-36 prompt changed:\n%q", suite[35].Prompt)
	}

	// Each call must return an independent slice for safe app-side modification.
	suite[0].Prompt = "changed"
	if FingerprintSuite()[0].Prompt != firstPrompt {
		t.Error("FingerprintSuite returned shared mutable challenge state")
	}
}

func TestPrefixTextMatchesParagraphAlgorithm(t *testing.T) {
	paragraphs := make([]string, 0, 3)
	words := 0
	for i := 0; words < 96; i++ {
		paragraph := enrollmentPrefixParagraphs[(i+2)%len(enrollmentPrefixParagraphs)]
		paragraphs = append(paragraphs, paragraph)
		words += len(strings.Fields(paragraph))
	}
	want := strings.Join(paragraphs, " ")
	if got := PrefixText(96, 2); got != want {
		t.Fatalf("PrefixText mismatch\n got: %q\nwant: %q", got, want)
	}
	if got := PrefixText(0, 0); got != "" {
		t.Fatalf("PrefixText(0, 0) = %q, want empty", got)
	}
}

func TestCompletionURL(t *testing.T) {
	tests := []struct {
		base   string
		format string
		want   string
	}{
		{"https://api.example.com", APIFormatOpenAI, "https://api.example.com/v1/chat/completions"},
		{"https://api.example.com/", APIFormatOpenAI, "https://api.example.com/v1/chat/completions"},
		{"https://api.example.com/v1", APIFormatOpenAI, "https://api.example.com/v1/chat/completions"},
		{"https://api.example.com/v1/chat/completions", APIFormatOpenAI, "https://api.example.com/v1/chat/completions"},
		{"https://api.example.com", APIFormatAnthropic, "https://api.example.com/v1/messages"},
		{"https://api.example.com/v1", APIFormatAnthropic, "https://api.example.com/v1/messages"},
		{"https://api.example.com/v1/messages", APIFormatAnthropic, "https://api.example.com/v1/messages"},
	}
	for _, test := range tests {
		if got := CompletionURL(test.base, test.format); got != test.want {
			t.Errorf("CompletionURL(%q, %q) = %q, want %q", test.base, test.format, got, test.want)
		}
	}
}

func TestRequestCompletionOpenAIProtocol(t *testing.T) {
	t.Setenv("MODELDETECTOR_USER_AGENT", "")
	t.Setenv("GPT56_USER_AGENT", "")
	temperature := 0.25
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != DefaultUpstreamUserAgent {
			t.Errorf("User-Agent = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if body["model"] != "model-a" || body["temperature"] != 0.25 {
			t.Errorf("request body = %#v", body)
		}
		messages, ok := body["messages"].([]any)
		if !ok || len(messages) != 2 {
			t.Errorf("messages = %#v", body["messages"])
		} else {
			if messages[0].(map[string]any)["role"] != "system" || messages[1].(map[string]any)["content"] != "choose" {
				t.Errorf("messages = %#v", messages)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":[{"text":"12,"},{"text":"34"}]},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	client := &CompletionClient{RetryBaseDelay: -1}
	text, err := client.RequestCompletion(context.Background(), CompletionRequest{
		BaseURL: server.URL, APIKey: "secret", APIModel: "model-a", Prompt: "choose",
		Temperature: &temperature, APIFormat: APIFormatOpenAI, SystemPrompt: "be precise",
	})
	if err != nil {
		t.Fatalf("RequestCompletion: %v", err)
	}
	if text != "12,34" {
		t.Fatalf("content = %q, want 12,34", text)
	}
}

func TestRequestCompletionAutoFallsBackToAnthropic(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/v1/chat/completions":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"openai unavailable"}}`))
		case "/v1/messages":
			if r.Header.Get("x-api-key") != "key" || r.Header.Get("Authorization") != "Bearer key" {
				t.Errorf("Anthropic authentication headers missing")
			}
			if r.Header.Get("anthropic-version") != "2023-06-01" {
				t.Errorf("anthropic-version missing")
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode Anthropic request: %v", err)
			}
			if body["max_tokens"] != float64(4096) || body["system"] != "system text" {
				t.Errorf("Anthropic body = %#v", body)
			}
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"1, "},{"type":"image","text":"ignored"},{"type":"text","text":"2"}],"stop_reason":"end_turn"}`))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := &CompletionClient{RetryBaseDelay: -1}
	text, err := client.RequestCompletion(context.Background(), CompletionRequest{
		BaseURL: server.URL, APIKey: "key", APIModel: "model", Prompt: "prompt",
		APIFormat: APIFormatAuto, SystemPrompt: "system text",
	})
	if err != nil {
		t.Fatalf("auto RequestCompletion: %v", err)
	}
	if text != "1, 2" || requests.Load() != 2 {
		t.Fatalf("text = %q, requests = %d; want 1, 2 and 2", text, requests.Load())
	}
}

func TestRequestCompletionRetriesRetryableStatus(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"busy"}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	client := &CompletionClient{RetryBaseDelay: -1, Timeout: time.Second}
	text, err := client.RequestCompletion(context.Background(), CompletionRequest{
		BaseURL: server.URL, APIModel: "m", APIFormat: APIFormatOpenAI,
	})
	if err != nil || text != "ok" {
		t.Fatalf("text = %q, err = %v", text, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestRequestCompletionDoesNotRetryPermanentStatus(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad model"}}`))
	}))
	defer server.Close()
	client := &CompletionClient{RetryBaseDelay: -1}
	_, err := client.RequestCompletion(context.Background(), CompletionRequest{
		BaseURL: server.URL, APIModel: "m", APIFormat: APIFormatOpenAI,
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 400: bad model") {
		t.Fatalf("error = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestRequestCompletionTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"late"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	client := &CompletionClient{RetryBaseDelay: -1, Timeout: 20 * time.Millisecond, MaxAttempts: 1}
	_, err := client.RequestCompletion(context.Background(), CompletionRequest{
		BaseURL: server.URL, APIFormat: APIFormatOpenAI,
	})
	if err == nil || !strings.Contains(err.Error(), "无法连接接口") {
		t.Fatalf("timeout error = %v", err)
	}
}

func TestCompletionRefusalAndTruncation(t *testing.T) {
	tests := []struct {
		name    string
		format  string
		payload map[string]any
		want    string
	}{
		{
			name: "Anthropic refusal", format: APIFormatAnthropic,
			payload: map[string]any{"content": []any{map[string]any{"type": "text", "text": "no"}}, "stop_reason": "refusal"},
			want:    "模型拒绝生成",
		},
		{
			name: "Anthropic truncation", format: APIFormatAnthropic,
			payload: map[string]any{"content": []any{}, "stop_reason": "max_tokens"},
			want:    "max_tokens 截断",
		},
		{
			name: "OpenAI length", format: APIFormatOpenAI,
			payload: map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "partial"}, "finish_reason": "length"}}},
			want:    "回答未正常完成（length）",
		},
		{
			name: "OpenAI filter", format: APIFormatOpenAI,
			payload: map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "no"}, "finish_reason": "content_filter"}}},
			want:    "回答未正常完成（content_filter）",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := decodeCompletionPayload(test.payload, test.format)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestCompactUpstreamError(t *testing.T) {
	waf := compactUpstreamError("<html>Cloudflare Attention Required</html>", "")
	if !strings.Contains(waf, "Cloudflare/WAF") {
		t.Fatalf("WAF error = %q", waf)
	}
	if got := compactUpstreamError("", "Not Found"); got != "Not Found" {
		t.Fatalf("fallback = %q", got)
	}
	if got := compactUpstreamError(strings.Repeat("x", 600), ""); len([]rune(got)) != 500 {
		t.Fatalf("compact error length = %d, want 500", len([]rune(got)))
	}
}

func TestMakeRowAndEnrollmentBankSummary(t *testing.T) {
	text := enrollmentTestNumbers(80)
	prompt := "prompt"
	row, err := MakeRow("model label", text, "query-condition", "query-01", RowOptions{
		ExpectedCount: 100, Temperature: 0.5, BankID: "bank", Provider: "api", Prompt: &prompt,
	})
	if err != nil {
		t.Fatalf("MakeRow: %v", err)
	}
	if row["strict_valid"] != true || row["parsed_count"] != 80 || row["strict_threshold"] != 80 {
		t.Fatalf("row admission fields = %#v", row)
	}
	if row["prompt_key"] != CanonicalSuitePromptKeys["query-01"] || row["prompt"] != "prompt" {
		t.Fatalf("row prompt metadata = %#v", row)
	}
	if row["row_id"] != row["parent_row_id"] || !strings.HasPrefix(row["row_id"].(string), "query-condition-") {
		t.Fatalf("row IDs = %#v / %#v", row["row_id"], row["parent_row_id"])
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000000+00:00", row["collected_at"].(string)); err != nil {
		t.Fatalf("collected_at = %q: %v", row["collected_at"], err)
	}

	invalid, err := MakeRow("m", text, "manual", "manual-x")
	if err != nil {
		t.Fatal(err)
	}
	// Manual rows use the 80-number threshold and manual transport/provider.
	if invalid["strict_valid"] != true || invalid["wrapper_transport"] != "manual_import" || invalid["provider"] != "manual" {
		t.Fatalf("manual row = %#v", invalid)
	}
	short, err := MakeRow("m", enrollmentTestNumbers(79), "manual", "manual-y")
	if err != nil {
		t.Fatal(err)
	}
	if short["strict_valid"] != false {
		t.Fatal("79-number manual row was accepted")
	}

	summary := EnrollmentBankSummary(map[string]any{
		"calibration": map[string]any{"default": true},
		"models": []any{
			map[string]any{"id": "a", "display_name": "A", "response_count": 2, "valid_number_count": 160},
			map[string]any{"id": "b", "display_name": "B", "response_count": json.Number("3"), "valid_number_count": 240},
		},
	})
	if summary["model_count"] != 2 || summary["response_count"] != 5 || summary["number_count"] != 400 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestAppendRowsWritesUTF8JSONL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "rows.jsonl")
	rows := []map[string]any{{"text": "中文<1>&2"}, {"text": "next"}}
	if err := AppendRows(rows, path); err != nil {
		t.Fatalf("AppendRows: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "中文<1>&2") || strings.Contains(text, `\u003c`) {
		t.Fatalf("JSONL was HTML/ASCII escaped: %s", text)
	}
	if strings.Count(text, "\n") != 2 {
		t.Fatalf("JSONL = %q, want two lines", text)
	}
}

func TestEnrollManualFiltersAndRebuilds(t *testing.T) {
	directory := t.TempDir()
	store := EnrollmentStore{
		DataFile: filepath.Join(directory, "reference.jsonl"),
		BankFile: filepath.Join(directory, "bank.json"),
		BankID:   "custom",
	}
	pasted := enrollmentTestNumbers(80) + "\n===OUTPUT===\n" + enrollmentTestNumbers(79) + "\n  ===OUTPUT===  \n"
	result, err := EnrollManual("手工模型", pasted, store)
	if err != nil {
		t.Fatalf("EnrollManual: %v", err)
	}
	if result["submitted"] != 2 || result["accepted"] != 1 || result["rejected"] != 1 {
		t.Fatalf("manual result = %#v", result)
	}
	parsed, ok := result["parsed_numbers"].([]int)
	if !ok || len(parsed) != 2 || parsed[0] != 80 || parsed[1] != 79 {
		t.Fatalf("parsed_numbers = %#v", result["parsed_numbers"])
	}
	bank := result["bank"].(map[string]any)
	if bank["model_count"] != 1 || bank["response_count"] != 1 || bank["number_count"] != 80 {
		t.Fatalf("bank summary = %#v", bank)
	}
	rows, err := readEnrollmentRows(store.DataFile)
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored rows = %d, err = %v", len(rows), err)
	}
	if rows[0]["source"] != "手工模型" || rows[0]["bank_id"] != "custom" || len(rows[0]["numbers"].([]int)) != 80 {
		t.Fatalf("stored row = %#v", rows[0])
	}
	if _, err := os.Stat(store.BankFile); err != nil {
		t.Fatalf("bank file not written: %v", err)
	}
}

func TestEnrollAutomaticCanonicalSampling(t *testing.T) {
	var calls atomic.Int32
	prompts := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		messages := body["messages"].([]any)
		last := messages[len(messages)-1].(map[string]any)["content"].(string)
		prompts <- last
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": enrollmentTestNumbers(400)}, "finish_reason": "stop"}},
		})
	}))
	defer server.Close()
	directory := t.TempDir()
	store := EnrollmentStore{DataFile: filepath.Join(directory, "rows.jsonl"), BankFile: filepath.Join(directory, "bank.json"), BankID: "auto"}
	result, err := EnrollAutomatic(context.Background(), AutomaticEnrollmentRequest{
		BaseURL: server.URL, APIModel: "api-model", ModelLabel: "label", SampleCount: 3,
		APIFormat: APIFormatOpenAI, Store: store, Client: &CompletionClient{RetryBaseDelay: -1},
	})
	if err != nil {
		t.Fatalf("EnrollAutomatic: %v", err)
	}
	if result["requested"] != 3 || result["accepted"] != 3 || result["rejected"] != 0 || calls.Load() != 3 {
		t.Fatalf("automatic result = %#v, calls = %d", result, calls.Load())
	}
	close(prompts)
	seen := make([]string, 0, 3)
	for prompt := range prompts {
		seen = append(seen, prompt)
	}
	suite := FingerprintSuite()
	for _, index := range []int{0, 12, 24} {
		found := false
		for _, prompt := range seen {
			if prompt == suite[index].Prompt {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("selected query-%02d prompt was not sent", index+1)
		}
	}
	rows, err := readEnrollmentRows(store.DataFile)
	if err != nil || len(rows) != 3 {
		t.Fatalf("stored rows = %d, err = %v", len(rows), err)
	}
	challengeIDs := map[string]bool{}
	for _, row := range rows {
		challengeIDs[row["challenge_id"].(string)] = true
		if row["temperature"] != "provider_default" || row["prompt_key"] != CanonicalSuitePromptKeys[row["challenge_id"].(string)] {
			t.Errorf("automatic row metadata = %#v", row)
		}
	}
	for _, id := range []string{"query-01", "query-13", "query-25"} {
		if !challengeIDs[id] {
			t.Errorf("missing %s in %#v", id, challengeIDs)
		}
	}
}

func TestEnrollAutomaticRetriesInsufficientOutputWithoutWriting(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": enrollmentTestNumbers(10)}, "finish_reason": "stop"}},
		})
	}))
	defer server.Close()
	directory := t.TempDir()
	store := EnrollmentStore{DataFile: filepath.Join(directory, "rows.jsonl"), BankFile: filepath.Join(directory, "bank.json")}
	_, err := EnrollAutomatic(context.Background(), AutomaticEnrollmentRequest{
		BaseURL: server.URL, ModelLabel: "label", SampleCount: 3, APIFormat: APIFormatOpenAI,
		Store: store, Client: &CompletionClient{RetryBaseDelay: -1},
	})
	if err == nil || !strings.Contains(err.Error(), "没有获得可用回答") {
		t.Fatalf("error = %v", err)
	}
	if calls.Load() != 6 {
		t.Fatalf("calls = %d, want two attempts for each of three tasks", calls.Load())
	}
	if _, statErr := os.Stat(store.DataFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("data file was modified after total rejection: %v", statErr)
	}
	if _, statErr := os.Stat(store.BankFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("bank file was modified after total rejection: %v", statErr)
	}
}

func TestEnrollAutomaticRejectsInvalidSampleCount(t *testing.T) {
	for _, count := range []int{0, 2, 37} {
		_, err := EnrollAutomatic(context.Background(), AutomaticEnrollmentRequest{SampleCount: count})
		if err == nil || !strings.Contains(err.Error(), "3 到 36") {
			t.Errorf("sample count %d error = %v", count, err)
		}
	}
}

func TestSplitManualBlocks(t *testing.T) {
	input := " first \r\n===OUTPUT===\r\n second\n\t===OUTPUT===\t\nthird"
	blocks := splitManualBlocks(input)
	if len(blocks) != 3 {
		t.Fatalf("blocks = %#v", blocks)
	}
	for index, want := range []string{"first", "second", "third"} {
		if strings.TrimSpace(blocks[index]) != want {
			t.Errorf("block %d = %q, want %q", index, blocks[index], want)
		}
	}
}

func TestReadEnrollmentRowsRejectsMalformedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.jsonl")
	if err := os.WriteFile(path, []byte("{not-json}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := readEnrollmentRows(path)
	if err == nil || !strings.Contains(err.Error(), "解析 JSONL") {
		t.Fatalf("error = %v", err)
	}
}

func TestEnrollmentContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &CompletionClient{RetryBaseDelay: -1}
	_, err := client.RequestCompletion(ctx, CompletionRequest{BaseURL: "http://example.invalid", APIFormat: APIFormatAuto})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func enrollmentTestNumbers(count int) string {
	values := make([]string, count)
	for index := range values {
		values[index] = fmt.Sprintf("%d", index%355+1)
	}
	return strings.Join(values, ",")
}

// Keep bufio imported in this test file's JSONL coverage explicit: JSONL emitted
// by AppendRows must always be consumable line by line.
func TestAppendRowsLineOriented(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rows.jsonl")
	if err := AppendRows([]map[string]any{{"text": enrollmentTestNumbers(80)}}, path); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), 1024*1024)
	if !scanner.Scan() {
		t.Fatalf("missing JSONL row: %v", scanner.Err())
	}
	var row map[string]any
	if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
		t.Fatalf("invalid JSONL row: %v", err)
	}
	if row["text"] != enrollmentTestNumbers(80) {
		t.Fatal("JSONL round trip changed text")
	}
}
