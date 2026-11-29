package papers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"atoman/internal/platform/apperr"
)

// A complete /responses endpoint is an explicit protocol selection, not a
// different provider. Model discovery still uses the normalized base URL.
func paperAIRequestBase(raw string) (string, bool) {
	base, ok := paperAIAllowedBase(raw)
	if !ok {
		return "", false
	}
	if strings.HasSuffix(strings.TrimRight(strings.TrimSpace(raw), "/"), "/responses") {
		return base + "/responses", true
	}
	return base, true
}

var paperAINewChatModel = regexp.MustCompile(`(?i)(?:^|/)(?:gpt-(?:5|6)(?:[.-]|$)|o[1-9](?:[.-]|$))`)

func paperAIChatTokenField(base, model string) string {
	if base == paperAIDefaultBase || paperAINewChatModel.MatchString(model) {
		return "max_completion_tokens"
	}
	return "max_tokens"
}

// Never surface third-party response bodies or automatically retry a paid POST.
func paperAIChatStatusError(status int) error {
	code := "papers.ai_provider_rejected"
	switch {
	case status == 401 || status == 403:
		code = "papers.ai_provider_auth"
	case status == 402:
		code = "papers.ai_provider_quota"
	case status == 429:
		code = "papers.ai_provider_rate"
	case status == 400 || status == 404 || status == 405 || status == 422:
		code = "papers.ai_chat_unsupported"
	case status >= 500:
		code = "papers.ai_provider_server"
	case status >= 300 && status < 400:
		code = "papers.ai_provider_redirect"
	}
	return apperr.New(http.StatusBadGateway, code, "AI provider rejected the request", map[string]any{"upstream_status": status})
}

func callPaperAIResponses(ctx context.Context, client *http.Client, endpoint, model, key, instructions, input string, maxTokens int) (paperAISuggestion, error) {
	var result paperAISuggestion
	payload := map[string]any{"model": model, "input": input, "max_output_tokens": maxTokens, "stream": false, "store": false}
	if instructions != "" {
		payload["instructions"] = instructions
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return result, paperAIProviderError("papers.ai_invalid_request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return result, paperAIProviderError("papers.ai_unavailable")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return result, paperAITransportError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return result, paperAIChatStatusError(res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, (512<<10)+1))
	if err != nil {
		if ctx.Err() != nil {
			return result, paperAITransportError(ctx.Err())
		}
		return result, paperAIProviderError("papers.ai_invalid_response")
	}
	if len(body) > 512<<10 {
		return result, paperAIProviderError("papers.ai_invalid_response")
	}
	var decoded struct {
		Status string          `json:"status"`
		Error  json.RawMessage `json:"error"`
		Output []struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Status  string `json:"status"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			Input  int64 `json:"input_tokens"`
			Output int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &decoded) != nil {
		return result, paperAIProviderError("papers.ai_invalid_response")
	}
	if decoded.Status != "completed" || len(decoded.Error) > 0 && string(decoded.Error) != "null" {
		return result, paperAIProviderError("papers.ai_incomplete_response")
	}
	var parts []string
	for _, item := range decoded.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" || (item.Status != "" && item.Status != "completed") {
			return result, paperAIProviderError("papers.ai_invalid_response")
		}
		for _, content := range item.Content {
			if content.Type != "output_text" {
				return result, paperAIProviderError("papers.ai_invalid_response")
			}
			parts = append(parts, content.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if !paperAIValidText(text, paperAIResponseLimit) || strings.TrimSpace(text) == "" || strings.Contains(text, key) {
		return result, paperAIProviderError("papers.ai_invalid_response")
	}
	result.Text = text
	if decoded.Usage.Input > 0 && decoded.Usage.Input <= 10000000 {
		result.InputTokens = decoded.Usage.Input
	}
	if decoded.Usage.Output > 0 && decoded.Usage.Output <= 10000000 {
		result.OutputTokens = decoded.Usage.Output
	}
	return result, nil
}
