package papers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPaperAIReasoningEffortWire(t *testing.T) {
	for _, mode := range []string{wireChat, wireChatAlt, wireResponses, wireCodex} {
		for _, effort := range []string{"", "low", "medium", "high", "xhigh"} {
			t.Run(mode+"_"+effort, func(t *testing.T) {
				const base = "https://provider.example.net/v1"
				prompt := paperAIPrompt{Task: "explain", Instruction: "Explain", Source: paperAIContextText{Path: "main.tex", Text: "Original"}, ReasoningEffort: effort}
				client := &http.Client{Transport: aiRoundTripper(func(r *http.Request) (*http.Response, error) {
					var p map[string]any
					require.NoError(t, json.NewDecoder(r.Body).Decode(&p))
					body := ""
					if mode == wireChat || mode == wireChatAlt {
						require.Equal(t, base+"/chat/completions", r.URL.String())
						require.NotContains(t, p, "reasoning")
						if effort == "" {
							require.NotContains(t, p, "reasoning_effort")
						} else {
							require.Equal(t, effort, p["reasoning_effort"])
						}
						body = `{"choices":[{"finish_reason":"stop","message":{"content":"Answer"}}]}`
					} else {
						require.Equal(t, base+"/responses", r.URL.String())
						require.NotContains(t, p, "reasoning_effort")
						if effort == "" {
							require.NotContains(t, p, "reasoning")
						} else {
							require.Equal(t, map[string]any{"effort": effort}, p["reasoning"])
						}
						body = `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Answer"}]}]}`
					}
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})}
				result, err := callPaperAIWithWire(context.Background(), client, base, "gpt-6.1-sol", "synthetic-effort-key", prompt, mode)
				require.NoError(t, err)
				require.Equal(t, "Answer", result.Text)
			})
		}
	}
	require.False(t, paperAIValidEffort("invalid"))
	require.False(t, paperAISupportsEffort("gpt-4o"))
	require.True(t, paperAISupportsEffort("gpt-6.1-sol"))
}
