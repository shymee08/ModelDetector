package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	// APIFormatAuto probes OpenAI first and Anthropic second.
	APIFormatAuto      = "auto"
	APIFormatOpenAI    = "openai"
	APIFormatAnthropic = "anthropic"

	DefaultUpstreamUserAgent = "Codex Desktop/0.147.0-alpha.1.2 (Windows 10.0.26200; x86_64) unknown (codex_exec; 0.147.0-alpha.1.2)"
	defaultMaxAttempts       = 3
	defaultRetryBaseDelay    = time.Second
	defaultUpstreamTimeout   = 240 * time.Second
)

var retryableHTTPStatus = map[int]bool{
	http.StatusRequestTimeout:      true,
	http.StatusTooManyRequests:     true,
	http.StatusInternalServerError: true,
	http.StatusBadGateway:          true,
	http.StatusServiceUnavailable:  true,
	http.StatusGatewayTimeout:      true,
}

// CompletionRequest describes one logical completion. In auto mode each protocol
// has its own retry sequence, just as in the Python implementation.
type CompletionRequest struct {
	BaseURL      string
	APIKey       string
	APIModel     string
	Prompt       string
	Temperature  *float64
	APIFormat    string
	SystemPrompt string
}

// CompletionClient controls upstream HTTP behavior. A zero value is usable.
// Set RetryBaseDelay to a negative duration to disable retry delays (useful in tests).
type CompletionClient struct {
	HTTPClient     *http.Client
	Timeout        time.Duration
	MaxAttempts    int
	RetryBaseDelay time.Duration
}

func (c *CompletionClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *CompletionClient) timeout() time.Duration {
	if c != nil && c.Timeout > 0 {
		return c.Timeout
	}
	return defaultUpstreamTimeout
}

func (c *CompletionClient) maxAttempts() int {
	if c != nil && c.MaxAttempts > 0 {
		return c.MaxAttempts
	}
	return defaultMaxAttempts
}

func (c *CompletionClient) retryBaseDelay() time.Duration {
	if c != nil && c.RetryBaseDelay != 0 {
		return c.RetryBaseDelay
	}
	return defaultRetryBaseDelay
}

// UpstreamUserAgent resolves the environment overrides in their original order.
func UpstreamUserAgent() string {
	if value := strings.TrimSpace(os.Getenv("MODELDETECTOR_USER_AGENT")); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv("GPT56_USER_AGENT")); value != "" {
		return value
	}
	return DefaultUpstreamUserAgent
}

// CompletionURL appends only the missing protocol-specific endpoint components.
func CompletionURL(baseURL, apiFormat string) string {
	normalized := strings.TrimRight(baseURL, "/")
	if apiFormat == APIFormatAnthropic {
		if strings.HasSuffix(normalized, "/messages") {
			return normalized
		}
		if strings.HasSuffix(normalized, "/v1") {
			return normalized + "/messages"
		}
		return normalized + "/v1/messages"
	}
	if strings.HasSuffix(normalized, "/chat/completions") {
		return normalized
	}
	if strings.HasSuffix(normalized, "/v1") {
		return normalized + "/chat/completions"
	}
	return normalized + "/v1/chat/completions"
}

// RequestCompletion uses a default CompletionClient.
func RequestCompletion(ctx context.Context, request CompletionRequest) (string, error) {
	return (&CompletionClient{}).RequestCompletion(ctx, request)
}

// RequestCompletion executes a completion with retry, timeout and optional
// OpenAI-to-Anthropic protocol probing.
func (c *CompletionClient) RequestCompletion(ctx context.Context, request CompletionRequest) (string, error) {
	format := request.APIFormat
	if format == "" {
		format = APIFormatAuto
	}
	if format != APIFormatAuto {
		if format != APIFormatOpenAI && format != APIFormatAnthropic {
			return "", fmt.Errorf("未知接口格式：%s", format)
		}
		return c.requestCompletionFormat(ctx, request, format)
	}

	errorsByFormat := make([]string, 0, 2)
	for _, candidate := range []string{APIFormatOpenAI, APIFormatAnthropic} {
		text, err := c.requestCompletionFormat(ctx, request, candidate)
		if err == nil {
			return text, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		errorsByFormat = append(errorsByFormat, candidate+": "+err.Error())
	}
	return "", fmt.Errorf("接口格式自动探测失败；%s", strings.Join(errorsByFormat, "；"))
}

func (c *CompletionClient) requestCompletionFormat(ctx context.Context, request CompletionRequest, apiFormat string) (string, error) {
	bodyData := make(map[string]any)
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	headers.Set("User-Agent", UpstreamUserAgent())

	messages := make([]map[string]any, 0, 2)
	if apiFormat == APIFormatAnthropic {
		bodyData["model"] = request.APIModel
		bodyData["max_tokens"] = 4096
		bodyData["messages"] = []map[string]any{{"role": "user", "content": request.Prompt}}
		if request.SystemPrompt != "" {
			bodyData["system"] = request.SystemPrompt
		}
		headers.Set("x-api-key", request.APIKey)
		headers.Set("Authorization", "Bearer "+request.APIKey)
		headers.Set("anthropic-version", "2023-06-01")
	} else {
		if request.SystemPrompt != "" {
			messages = append(messages, map[string]any{"role": "system", "content": request.SystemPrompt})
		}
		messages = append(messages, map[string]any{"role": "user", "content": request.Prompt})
		bodyData["model"] = request.APIModel
		bodyData["messages"] = messages
		headers.Set("Authorization", "Bearer "+request.APIKey)
	}
	if request.Temperature != nil {
		bodyData["temperature"] = *request.Temperature
	}

	body, err := json.Marshal(bodyData)
	if err != nil {
		return "", fmt.Errorf("编码请求失败：%w", err)
	}
	url := CompletionURL(request.BaseURL, apiFormat)
	maxAttempts := c.maxAttempts()
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, c.timeout())
		httpRequest, requestErr := http.NewRequestWithContext(attemptCtx, http.MethodPost, url, bytes.NewReader(body))
		if requestErr != nil {
			cancel()
			return "", fmt.Errorf("无法创建接口请求：%w", requestErr)
		}
		httpRequest.Header = headers.Clone()
		response, requestErr := c.httpClient().Do(httpRequest)
		if requestErr != nil {
			cancel()
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if attempt < maxAttempts {
				if err := sleepBeforeRetry(ctx, c.retryBaseDelay(), attempt); err != nil {
					return "", err
				}
				continue
			}
			return "", fmt.Errorf("无法连接接口：%v%s", requestErr, retriedSuffix(attempt))
		}

		responseBody, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		cancel()
		if readErr != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if attempt < maxAttempts {
				if err := sleepBeforeRetry(ctx, c.retryBaseDelay(), attempt); err != nil {
					return "", err
				}
				continue
			}
			return "", fmt.Errorf("无法读取接口响应：%w%s", readErr, retriedSuffix(attempt))
		}
		if closeErr != nil {
			return "", fmt.Errorf("关闭接口响应失败：%w", closeErr)
		}

		if response.StatusCode < 200 || response.StatusCode >= 300 {
			message := compactUpstreamError(strings.TrimSpace(string(responseBody)), http.StatusText(response.StatusCode))
			if attempt < maxAttempts && retryableHTTPStatus[response.StatusCode] {
				if err := sleepBeforeRetry(ctx, c.retryBaseDelay(), attempt); err != nil {
					return "", err
				}
				continue
			}
			return "", fmt.Errorf("HTTP %d: %s%s", response.StatusCode, message, retriedSuffix(attempt))
		}

		var payload map[string]any
		if err := json.Unmarshal(responseBody, &payload); err != nil {
			return "", fmt.Errorf("解析接口响应失败：%w", err)
		}
		return decodeCompletionPayload(payload, apiFormat)
	}
	return "", errors.New("上游请求未返回结果")
}

func retriedSuffix(attempt int) string {
	if attempt <= 1 {
		return ""
	}
	return fmt.Sprintf("（已自动重试 %d 次）", attempt-1)
}

func sleepBeforeRetry(ctx context.Context, base time.Duration, attempt int) error {
	if base < 0 {
		return nil
	}
	delay := base*time.Duration(attempt) + time.Duration(mathrand.Float64()*float64(500*time.Millisecond))
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func looksLikeWAFBlock(text string) bool {
	lowered := strings.ToLower(text)
	for _, marker := range []string{"cloudflare", "just a moment", "cf-ray", "access denied", "attention required"} {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

func compactUpstreamError(details, fallback string) string {
	text := strings.TrimSpace(details)
	if text == "" {
		text = strings.TrimSpace(fallback)
	}
	if text == "" {
		return "上游接口返回错误"
	}
	if looksLikeWAFBlock(text) {
		return "请求被上游网关拦截（Cloudflare/WAF 拦截页）。请确认 base_url 指向 API 端点而非网页地址、API Key 有效，或该服务是否限制当前网络/IP"
	}
	if strings.HasPrefix(text, "<") || (!strings.Contains(text, "{") && strings.Contains(strings.ToLower(text), "html")) {
		return truncateRunes(text, 200)
	}
	var payload any
	if json.Unmarshal([]byte(text), &payload) == nil {
		if object, ok := payload.(map[string]any); ok {
			if upstreamError, exists := object["error"]; exists {
				switch value := upstreamError.(type) {
				case map[string]any:
					if message, ok := value["message"].(string); ok && message != "" {
						return message
					}
					encoded, _ := json.Marshal(value)
					return string(encoded)
				case nil:
				case string:
					if value != "" {
						return value
					}
				default:
					return fmt.Sprint(value)
				}
			}
			encoded, _ := json.Marshal(object)
			return truncateRunes(string(encoded), 500)
		}
	}
	return truncateRunes(text, 500)
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func decodeCompletionPayload(payload map[string]any, apiFormat string) (string, error) {
	if apiFormat == APIFormatAnthropic {
		blocks, ok := payload["content"].([]any)
		if !ok {
			return "", errors.New("Anthropic 响应缺少 content")
		}
		var content strings.Builder
		for _, item := range blocks {
			block, ok := item.(map[string]any)
			if !ok || block["type"] != "text" {
				continue
			}
			if text, ok := block["text"].(string); ok {
				content.WriteString(text)
			}
		}
		switch payload["stop_reason"] {
		case "refusal":
			return "", errors.New("模型拒绝生成，本次回答不计入")
		case "max_tokens":
			return "", errors.New("回答因 max_tokens 截断，本次回答不计入")
		}
		return content.String(), nil
	}

	choices, ok := payload["choices"].([]any)
	if !ok || len(choices) == 0 {
		return "", errors.New("OpenAI 响应缺少 choices")
	}
	choice, ok := choices[0].(map[string]any)
	if !ok {
		return "", errors.New("OpenAI 响应 choice 格式无效")
	}
	message, ok := choice["message"].(map[string]any)
	if !ok {
		return "", errors.New("OpenAI 响应缺少 message")
	}
	var content string
	switch value := message["content"].(type) {
	case string:
		content = value
	case []any:
		var joined strings.Builder
		for _, item := range value {
			if part, ok := item.(map[string]any); ok {
				if text, ok := part["text"].(string); ok {
					joined.WriteString(text)
				}
			}
		}
		content = joined.String()
	case nil:
		content = "None"
	default:
		content = fmt.Sprint(value)
	}
	if finishReason, ok := choice["finish_reason"].(string); ok && (finishReason == "length" || finishReason == "content_filter") {
		return "", fmt.Errorf("回答未正常完成（%s），本次回答不计入", finishReason)
	}
	return content, nil
}
