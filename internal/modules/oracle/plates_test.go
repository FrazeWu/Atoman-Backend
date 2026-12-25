package oracle

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlatesListNumericSortAndDetail(t *testing.T) {
	svc, r := setupOracleTestFixture(t)
	require.NoError(t, svc.db.Exec(`INSERT INTO oracle_documents VALUES ('doc2','H1012','doc1_rub.png','',0,0)`).Error)
	require.NoError(t, svc.db.Exec(`INSERT INTO oracle_sentences VALUES ('sent2','doc2','賓組',1)`).Error)
	require.NoError(t, svc.db.Exec(`INSERT INTO oracle_tokens VALUES ('tok3','sent2',0,0,'日','','10,10,20,20','["日"]')`).Error)
	require.NoError(t, svc.db.Exec(`INSERT INTO oracle_samples VALUES ('o:ri',0,'','tok3','doc2','10,10,20,20','H1012','sent2','H')`).Error)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oracle/plates?sort=num_asc&limit=10", nil))
	require.Equal(t, http.StatusOK, w.Code)

	var listResp struct {
		Data Page[PlateSummary] `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Equal(t, int64(2), listResp.Data.Total)
	require.Equal(t, "H1012", listResp.Data.Items[0].RubbingName)
	require.False(t, listResp.Data.Items[0].HasFacsimile)
	require.Equal(t, "日", listResp.Data.Items[0].PreviewGloss)
	require.Equal(t, "H20332", listResp.Data.Items[1].RubbingName)
	require.True(t, listResp.Data.Items[1].HasFacsimile)
	require.Equal(t, "目 日", listResp.Data.Items[1].PreviewGloss)

	dw := httptest.NewRecorder()
	r.ServeHTTP(dw, httptest.NewRequest(http.MethodGet, "/oracle/plate?document_id=doc1", nil))
	require.Equal(t, http.StatusOK, dw.Code)
	var detailResp struct {
		Data PlateDetail `json:"data"`
	}
	require.NoError(t, json.Unmarshal(dw.Body.Bytes(), &detailResp))
	require.Equal(t, "H20332", detailResp.Data.RubbingName)
	require.Equal(t, 2000, detailResp.Data.DocumentWidth)
	require.Len(t, detailResp.Data.Sentences, 1)
	require.Len(t, detailResp.Data.Sentences[0].Tokens, 2)
}

func TestDocumentDimensionsUsesPersistedColumnsWithoutArchiveIO(t *testing.T) {
	svc, _ := setupOracleTestFixture(t)
	svc.assets = nil
	require.NoError(t, svc.db.Exec(`UPDATE oracle_documents SET width=1234, height=5678 WHERE document_id='doc1'`).Error)
	w, h := svc.documentDimensions(t.Context(), "doc1")
	require.Equal(t, 1234, w)
	require.Equal(t, 5678, h)
}

func TestEntryInscriptionsAndHasReferenceFilter(t *testing.T) {
	_, r := setupOracleTestFixture(t)

	iw := httptest.NewRecorder()
	r.ServeHTTP(iw, httptest.NewRequest(http.MethodGet, "/oracle/entry/inscriptions?id=o:mu&page=1&limit=10", nil))
	require.Equal(t, http.StatusOK, iw.Code)
	var insResp struct {
		Data Page[PlateSentence] `json:"data"`
	}
	require.NoError(t, json.Unmarshal(iw.Body.Bytes(), &insResp))
	require.Equal(t, int64(1), insResp.Data.Total)
	require.Equal(t, "H20332", insResp.Data.Items[0].RubbingName)
	require.True(t, insResp.Data.Items[0].Tokens[0].Selected)
	require.False(t, insResp.Data.Items[0].Tokens[1].Selected)

	ew := httptest.NewRecorder()
	r.ServeHTTP(ew, httptest.NewRequest(http.MethodGet, "/oracle/entries?status=has_reference", nil))
	require.Equal(t, http.StatusOK, ew.Code)
	var entResp struct {
		Data Page[Entry] `json:"data"`
	}
	require.NoError(t, json.Unmarshal(ew.Body.Bytes(), &entResp))
	require.Equal(t, int64(3), entResp.Data.Total)
}
