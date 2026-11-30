package papers

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPaperAILargeManuscriptAnalysisAndPatchBudget(t *testing.T) {
	t.Setenv("PAPERS_AI_ENABLE", "true")
	f := newCompileHTTPFixture(t, false)
	var original model.PaperFile
	require.NoError(t, f.db.Where("id=?", f.project.MainFileID).First(&original).Error)
	// Synthetic LaTeX-heavy source, larger than the previous 48KiB limit.
	source := strings.Repeat("\\section{Methods}\n", 5500) + "Unique compile error"
	require.Greater(t, len(source), paperAISourceLimit)
	require.Less(t, len(source), paperAILargeSourceLimit)
	saved, err := f.svc.SaveFile(authctx.CurrentUser{ID: f.owner.UUID, Role: authctx.RoleUser}, f.project.ID, original.ID, source, original.Revision)
	require.NoError(t, err)
	attachment := model.PaperFile{ProjectID: f.project.ID, Path: "section.tex", Kind: "text", Content: strings.Repeat("Other synthetic text\n", 2200), Revision: 1}
	attachment.ID = uuid.New()
	attachment.SHA256 = hashText(attachment.Content)
	require.NoError(t, f.db.Create(&attachment).Error)
	require.Greater(t, len(attachment.Content), paperAIExtraFileLimit)
	calls := 0
	f.svc.aiCall = func(_ context.Context, base, model, key string, prompt paperAIPrompt) (paperAISuggestion, error) {
		calls++
		require.Equal(t, source, prompt.Source.Text)
		require.Len(t, prompt.Context, 1)
		require.Equal(t, attachment.Content, prompt.Context[0].Text)
		if prompt.Task == "project" {
			return paperAISuggestion{Text: `{"summary":"Repair","edits":[{"path":"main.tex","before":"Unique compile error","after":"Fixed"}]}`}, nil
		}
		return paperAISuggestion{Text: "Analysis"}, nil
	}
	in := paperAIInput{BaseURL: paperAIDefaultBase, Model: "test-model", APIKey: "synthetic-test-key", FileID: original.ID, BaseRevision: saved.Revision, Source: source, Task: "explain", Instruction: "Review", Context: []paperAIContextRef{{FileID: attachment.ID, Revision: 1}}, Consent: true}
	send := func(status int) {
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		res := f.request("POST", f.base()+"/ai/suggestions", string(raw), f.ownerToken)
		require.Equal(t, status, res.Code, res.Body.String())
	}
	send(200)
	in.Task = "project"
	in.ProjectRevision = saved.ProjectHeadRevision
	send(200)
	in.Task = "revise"
	send(400)
	in.Task = "explain"
	in.Source = strings.Repeat("x", paperAILargeSourceLimit+1)
	send(400)
	require.Equal(t, 2, calls)
	var after model.PaperFile
	require.NoError(t, f.db.Where("id=?", original.ID).First(&after).Error)
	require.Equal(t, source, after.Content)
}
