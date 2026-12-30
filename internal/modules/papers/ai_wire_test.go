package papers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"atoman/internal/platform/apperr"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPaperAIExplicitWireEndpoint(t *testing.T) {
	t.Setenv("PAPERS_AI_CUSTOM_BASE_URLS_ENABLE", "true")
	for raw, want := range map[string]string{
		"https://provider.example.net/v1/responses":        "https://provider.example.net/v1/responses",
		"https://provider.example.net/v1/v1/responses/":    "https://provider.example.net/v1/responses",
		"https://provider.example.net/v1/chat/completions": "https://provider.example.net/v1",
	} {
		got, ok := paperAIRequestBase(raw)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	for _, raw := range []string{"http://provider.example.net/v1/responses", "https://127.0.0.1/v1/responses", "https://provider.example.net/v1/responses?key=secret"} {
		_, ok := paperAIRequestBase(raw)
		require.False(t, ok)
	}
	require.Equal(t, "max_completion_tokens", paperAIChatTokenField("https://provider.example.net/v1", "gpt-6.2-sol"))
	require.Equal(t, "max_completion_tokens", paperAIChatTokenField("https://provider.example.net/v1", "gpt-5-mini"))
	require.Equal(t, "max_tokens", paperAIChatTokenField("https://provider.example.net/v1", "deepseek-chat"))
}

func TestPaperAIResponsesTransport(t *testing.T) {
	const endpoint = "https://provider.example.net/v1/responses"
	const key = "synthetic-test-key"
	prompt := paperAIPrompt{Task: "explain", Instruction: "Review", Source: paperAIContextText{Path: "main.tex", Text: "Source"}}
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"completed", `{"status":"completed","output":[{"type":"reasoning"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Review complete"}]}],"usage":{"input_tokens":17,"output_tokens":4}}`, "", 200},
		{"incomplete", `{"status":"incomplete","output":[]}`, "papers.ai_incomplete_response", 200},
		{"echo", `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"synthetic-test-key"}]}]}`, "papers.ai_invalid_response", 200},
		{"tools", `{"status":"completed","output":[{"type":"function_call"}]}`, "papers.ai_invalid_response", 200},
		{"unsupported", key, "papers.ai_chat_unsupported", 400},
		{"server", key, "papers.ai_provider_server", 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: aiRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, endpoint, r.URL.String())
				require.Equal(t, "POST", r.Method)
				require.Equal(t, "Bearer "+key, r.Header.Get("Authorization"))
				var p map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&p))
				require.Equal(t, false, p["store"])
				require.Equal(t, false, p["stream"])
				require.NotContains(t, p, "messages")
				require.NotContains(t, p, "tools")
				require.NotContains(t, p, "max_tokens")
				require.Equal(t, float64(4096), p["max_output_tokens"])
				require.Contains(t, p["input"], "Source")
				return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
			})}
			got, err := callPaperAIWithClient(context.Background(), client, endpoint, "gpt-6.2-sol", key, prompt)
			require.Equal(t, 1, calls)
			if tc.code == "" {
				require.NoError(t, err)
				require.Equal(t, "Review complete", got.Text)
				require.EqualValues(t, 17, got.InputTokens)
			} else {
				require.ErrorContains(t, err, tc.code)
				require.NotContains(t, err.Error(), key)
				require.Empty(t, got.Text)
			}
		})
	}
}
func TestPaperAIResponsesProbe(t *testing.T) {
	client := &http.Client{Transport: aiRoundTripper(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "https://provider.example.net/v1/responses", r.URL.String())
		var p map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&p))
		require.Equal(t, "Reply with OK.", p["input"])
		require.NotContains(t, p, "instructions")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`)), Request: r}, nil
	})}
	require.NoError(t, callPaperAIConnection(context.Background(), client, "https://provider.example.net/v1/responses", "gpt-6.2-sol", "synthetic-test-key"))
}
func TestPaperAIHTTPErrorDependency(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	paperAIHTTPError(c, paperAIChatStatusError(400))
	require.Equal(t, http.StatusFailedDependency, rec.Code)
	require.Contains(t, rec.Body.String(), "papers.ai_chat_unsupported")
	require.Contains(t, rec.Body.String(), `"upstream_status":400`)
	require.Equal(t, http.StatusBadGateway, apperr.FromError(paperAIChatStatusError(503)).HTTPStatus)
}

func TestPaperAIResponsesProbeAcceptsIncompleteReasoning(t *testing.T) {
	client := &http.Client{Transport: aiRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"reasoning"}]}`)), Request: r}, nil
	})}
	require.NoError(t, callPaperAIConnection(context.Background(), client, "https://provider.example.net/v1/responses", "gpt-6.2-sol", "synthetic-test-key"))
}
