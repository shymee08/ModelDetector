package infra

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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
