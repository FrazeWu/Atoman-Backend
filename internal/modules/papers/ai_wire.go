package papers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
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

// Return only fixed error classifications, never provider error text.
func paperAIWireStatusError(res *http.Response, protocol string) error {
	app := apperr.FromError(paperAIChatStatusError(res.StatusCode))
	app.Details["wire_protocol"] = protocol
	if res.StatusCode != 400 && res.StatusCode != 404 && res.StatusCode != 405 && res.StatusCode != 422 {
		return app
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (32<<10)+1))
	if err != nil || len(raw) > 32<<10 {
		return app
	}
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Param   string `json:"param"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	code := strings.ToLower(e.Error.Code)
	msg := strings.ToLower(e.Error.Message)
	reason := ""
	switch {
	case code == "model_not_found" || code == "model_not_supported" || code == "invalid_model" || strings.Contains(msg, "no available channel") || strings.Contains(msg, "model not found"):
		reason = "model_unavailable"
	case code == "insufficient_quota" || strings.Contains(msg, "insufficient quota") || strings.Contains(msg, "insufficient balance"):
		reason = "quota"
	case code == "unsupported_endpoint" || code == "invalid_endpoint" || code == "unsupported_api" || res.StatusCode == 405 || strings.Contains(msg, "unsupported endpoint") || strings.Contains(msg, "unknown endpoint") || strings.Contains(msg, "invalid url") || strings.Contains(msg, "only supports") && strings.Contains(msg, "/responses") || strings.Contains(msg, "only supported") && strings.Contains(msg, "/chat/completions"):
		reason = "endpoint"
	case code == "unsupported_parameter" || code == "unknown_parameter" || code == "unsupported_value" || code == "missing_required_parameter":
		switch e.Error.Param {
		case "stream":
			reason = "stream"
		case "input":
			reason = "input"
		case "instructions":
			reason = "instructions"
		case "max_output_tokens", "max_tokens", "max_completion_tokens":
			reason = "token_limit"
		case "reasoning", "reasoning_effort", "reasoning.effort", "effort":
			reason = "reasoning"
		case "store":
			reason = "store"
		default:
			reason = "parameter"
		}
	case strings.Contains(msg, "stream") && (strings.Contains(msg, "must be true") || strings.Contains(msg, "only streaming") || strings.Contains(msg, "streaming is required")):
		reason = "stream"
	case strings.Contains(msg, "reasoning_effort") || strings.Contains(msg, "reasoning.effort") || strings.Contains(msg, "reasoning effort"):
		reason = "reasoning"
	case strings.Contains(msg, "max_output_tokens") || strings.Contains(msg, "max_completion_tokens") || strings.Contains(msg, "max_tokens"):
		reason = "token_limit"
	case strings.Contains(msg, "instructions") && strings.Contains(msg, "required"):
		reason = "instructions"
	case strings.Contains(msg, "input") && (strings.Contains(msg, "array") || strings.Contains(msg, "list")):
		reason = "input"
	case strings.Contains(msg, "store") && (strings.Contains(msg, "must be false") || strings.Contains(msg, "unsupported")):
		reason = "store"
	}
	if reason != "" {
		app.Details["provider_reason"] = reason
	}
	return app
}

// Only accept a complete terminal response, not partial text deltas.
func paperAICompletedSSE(ctx context.Context, body io.Reader) ([]byte, error) {
	const limit = 2 << 20
	reader := &io.LimitedReader{R: body, N: limit + 1}
	scan := bufio.NewScanner(reader)
	scan.Buffer(make([]byte, 8192), 512<<10)
	var data bytes.Buffer
	for scan.Scan() {
		if ctx.Err() != nil {
			return nil, paperAITransportError(ctx.Err())
		}
		line := scan.Text()
		if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			if data.Len() > 512<<10 {
				return nil, paperAIProviderError("papers.ai_invalid_response")
			}
			continue
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		raw := data.String()
		data.Reset()
		if raw == "[DONE]" {
			break
		}
		var event struct {
			Type     string          `json:"type"`
			Response json.RawMessage `json:"response"`
		}
		if json.Unmarshal([]byte(raw), &event) != nil {
			return nil, paperAIProviderError("papers.ai_invalid_response")
		}
		switch event.Type {
		case "response.completed":
			if reader.N <= 0 || len(event.Response) == 0 {
				return nil, paperAIProviderError("papers.ai_invalid_response")
			}
			return event.Response, nil
		case "response.failed", "response.incomplete", "response.cancelled", "error":
			return nil, paperAIProviderError("papers.ai_incomplete_response")
		}
	}
	if ctx.Err() != nil {
		return nil, paperAITransportError(ctx.Err())
	}
	if reader.N <= 0 {
		return nil, paperAIProviderError("papers.ai_invalid_response")
	}
	return nil, paperAIProviderError("papers.ai_incomplete_response")
}

func callPaperAIResponses(ctx context.Context, client *http.Client, endpoint, model, key, instructions, input string, maxTokens int, mode string, efforts ...string) (paperAISuggestion, error) {
	var result paperAISuggestion
	payload := map[string]any{"model": model, "input": input, "max_output_tokens": maxTokens, "stream": false, "store": false}
	if mode == wireCodex {
		if instructions == "" {
			instructions = "Respond briefly to the user's message."
		}
		payload["stream"] = true
		payload["input"] = []map[string]any{{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": input}}}}
		delete(payload, "max_output_tokens")
	}
	if instructions != "" {
		payload["instructions"] = instructions
	}
	if len(efforts) > 0 && efforts[0] != "" {
		payload["reasoning"] = map[string]string{"effort": efforts[0]}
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
	if mode == wireCodex {
		req.Header.Set("Accept", "text/event-stream, application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return result, paperAITransportError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return result, paperAIWireStatusError(res, mode)
	}
	var body []byte
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if media == "text/event-stream" {
		body, err = paperAICompletedSSE(ctx, res.Body)
		if err != nil {
			return result, err
		}
	} else {
		body, err = io.ReadAll(io.LimitReader(res.Body, (512<<10)+1))
		if err != nil {
			if ctx.Err() != nil {
				return result, paperAITransportError(ctx.Err())
			}
			return result, paperAIProviderError("papers.ai_invalid_response")
		}
		if len(body) > 512<<10 {
			return result, paperAIProviderError("papers.ai_invalid_response")
		}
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
