package papers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"atoman/internal/platform/apperr"
	"github.com/stretchr/testify/require"
)

func TestPaperAICodexSSECompletedOnly(t *testing.T) {
	const key = "synthetic-sse-key"
	const base = "https://provider.example.net/v1"
	prompt := paperAIPrompt{Task: "revise", Instruction: "Revise", Source: paperAIContextText{Path: "main.tex", Text: "Original"}}
	completed := "data: " + `{"type":"response.completed","response":{"status":"completed","output":[{"type":"reasoning"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Replacement"}]}],"usage":{"input_tokens":12,"output_tokens":4}}}` + "\n\n"
	for _, tc := range []struct{ name, body, want string }{
		{"complete", "data: " + `{"type":"response.output_text.delta","delta":"partial"}` + "\n\n" + completed, ""},
		{"partial", "data: " + `{"type":"response.output_text.delta","delta":"partial"}` + "\n\ndata: [DONE]\n\n", "papers.ai_incomplete_response"},
		{"failed", "data: " + `{"type":"response.failed","response":{"status":"failed"}}` + "\n\n", "papers.ai_incomplete_response"},
		{"credential", strings.ReplaceAll(completed, "Replacement", key), "papers.ai_invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: aiRoundTripper(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, base+"/responses", r.URL.String())
				var p map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&p))
				require.Equal(t, true, p["stream"])
				require.Equal(t, false, p["store"])
				require.NotContains(t, p, "max_output_tokens")
				require.NotEmpty(t, p["instructions"])
				input, ok := p["input"].([]any)
				require.True(t, ok)
				require.Len(t, input, 1)
				require.Contains(t, input[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"], "Original")
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			got, err := callPaperAIWithWire(context.Background(), client, base, "gpt-6.1-sol", key, prompt, wireCodex)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				require.Empty(t, got.Text)
				require.NotContains(t, err.Error(), key)
			} else {
				require.NoError(t, err)
				require.Equal(t, "Replacement", got.Text)
				require.EqualValues(t, 12, got.InputTokens)
			}
		})
	}
}

func TestPaperAIAutoWireNegotiation(t *testing.T) {
	const base = "https://provider.example.net/v1"
	model := "gpt-6.1-sol"
	key := "synthetic-auto-cache-key"
	calls := []string{}
	call := func(root, mode string) (bool, error) {
		require.Equal(t, base, root)
		calls = append(calls, mode)
		if mode != wireResponses {
			return false, paperAIWireStatusError(&http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"unsupported_parameter","param":"stream","message":"private detail"}}`))}, mode)
		}
		return true, nil
	}
	got, err := paperAINegotiate(context.Background(), base, model, key, call)
	require.NoError(t, err)
	require.True(t, got)
	require.Equal(t, []string{wireCodex, wireResponses}, calls)
	calls = nil
	_, err = paperAINegotiate(context.Background(), base, model, key, call)
	require.NoError(t, err)
	require.Equal(t, []string{wireResponses}, calls)
	calls = nil
	_, err = paperAINegotiate(context.Background(), base, model, key+"2", call)
	require.NoError(t, err)
	require.Equal(t, []string{wireCodex, wireResponses}, calls)
}

func TestPaperAIAutoWireDoesNotRetryAmbiguousFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{400, `{"error":{"message":"unknown problem"}}`},
		{400, `{"error":{"code":"model_not_found"}}`},
		{401, "secret"}, {429, "secret"}, {503, "secret"},
	} {
		calls := 0
		_, err := paperAINegotiate(context.Background(), "https://provider.example.net/v1", "gpt-6.1-sol", "synthetic-noretry-key", func(root, mode string) (bool, error) {
			calls++
			return false, paperAIWireStatusError(&http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, mode)
		})
		require.Error(t, err)
		require.Equal(t, 1, calls)
	}
	calls := 0
	_, err := paperAINegotiate(context.Background(), "https://provider.example.net/v1", "gpt-6.1-sol", "synthetic-incomplete-key", func(root, mode string) (bool, error) {
		calls++
		return false, paperAIProviderError("papers.ai_incomplete_response")
	})
	require.Error(t, err)
	require.Equal(t, 1, calls)
}
func TestPaperAIWireErrorSafeCategories(t *testing.T) {
	err := paperAIWireStatusError(&http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"unknown_parameter","param":"max_output_tokens","message":"synthetic-secret"}}`))}, wireResponses)
	require.Equal(t, "token_limit", apperr.FromError(err).Details["provider_reason"])
	require.NotContains(t, err.Error(), "synthetic-secret")
}
func TestPaperAIChatAlternateTokenLimit(t *testing.T) {
	const base = "https://provider.example.net/v1"
	var modes []string
	_, err := paperAINegotiate(context.Background(), base, "chat-model", "synthetic-chat-alternate", func(root, mode string) (bool, error) {
		modes = append(modes, mode)
		if mode == wireChat {
			require.Equal(t, "max_tokens", paperAIWireTokenField(root, "chat-model", mode))
			return false, paperAIWireStatusError(&http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"unsupported_parameter","param":"max_tokens"}}`))}, mode)
		}
		require.Equal(t, "max_completion_tokens", paperAIWireTokenField(root, "chat-model", mode))
		return true, nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{wireChat, wireChatAlt}, modes)
}

// Third-party proxies often answer an unimplemented /responses path with a
// bare 404. That is pre-generation, so negotiation must fall back to chat.
func TestPaperAIAutoWirePlain404FallsBack(t *testing.T) {
	calls := []string{}
	got, err := paperAINegotiate(context.Background(), "https://provider.example.net/v1", "gpt-6.1-sol", "synthetic-plain404-key", func(root, mode string) (bool, error) {
		calls = append(calls, mode)
		if mode != wireChat {
			return false, paperAIWireStatusError(&http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("404 page not found"))}, mode)
		}
		return true, nil
	})
	require.NoError(t, err)
	require.True(t, got)
	require.Equal(t, []string{wireCodex, wireResponses, wireChat}, calls)
	// A recognised model error on 404 must still stop negotiation.
	err = paperAIWireStatusError(&http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"model_not_found"}}`))}, wireChat)
	require.Equal(t, "model_unavailable", apperr.FromError(err).Details["provider_reason"])
}
