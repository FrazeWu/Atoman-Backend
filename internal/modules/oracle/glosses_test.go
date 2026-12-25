package oracle

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEntryGlossesInListAndDetail(t *testing.T) {
	svc, r := setupOracleTestFixture(t)
	require.NoError(t, svc.db.Exec(
		`INSERT INTO oracle_entries VALUES ('o:zhen','obimd','ref','editorial_reference','dhewuxyotl','貞','["貞","鼎"]',1,10,5,'','','4')`,
	).Error)
	require.NoError(t, svc.db.Exec(
		`INSERT INTO oracle_entries VALUES ('o:pua','obimd','ref','editorial_reference','pua1','\U000a6d50','["\U000a6d50"]',1,1,1,'','','5')`,
	).Error)
	require.NoError(t, svc.db.Exec(`
INSERT INTO oracle_glosses (char, gloss, full_text, pinyin, fanqie, radical, volume, middle_chinese, phonology_pos, old_chinese, variant_of, source, license) VALUES
('貞', '卜問也。', '卜問也。从卜，貝以爲贄。', 'zhēn', '陟盈切', '卜', '03', 'trjeng', '梗開三平清知', '', '', 'shuowen', 'Apache-2.0'),
('鼎', '三足兩耳，和五味之寶器也。', '三足兩耳，和五味之寶器也。', 'dǐng', '都挺切', '鼎', '07', 'tengX', '梗開四上青端', '', '', 'shuowen', 'Apache-2.0'),
('目', '人眼。象形。', '人眼。象形。重童子也。', 'mù', '莫六切', '目', '04', 'mjuwk', '通開三入屋明', '', '', 'shuowen', 'Apache-2.0')
`).Error)

	lw := httptest.NewRecorder()
	r.ServeHTTP(lw, httptest.NewRequest(http.MethodGet, "/oracle/entries?sort=popular&limit=10", nil))
	require.Equal(t, http.StatusOK, lw.Code)
	var listResp struct {
		Data Page[Entry] `json:"data"`
	}
	require.NoError(t, json.Unmarshal(lw.Body.Bytes(), &listResp))

	byID := map[string]Entry{}
	for _, it := range listResp.Data.Items {
		byID[it.ID] = it
	}
	zhen := byID["o:zhen"]
	require.NotNil(t, zhen.Gloss)
	require.Equal(t, "貞", zhen.Gloss.Char)
	require.Equal(t, "卜問也。", zhen.Gloss.Gloss)
	require.Empty(t, zhen.Gloss.FullText, "list endpoint should keep gloss compact")
	require.Equal(t, "shuowen", zhen.Gloss.Source)

	require.Nil(t, byID["o:pua"].Gloss)

	dw := httptest.NewRecorder()
	r.ServeHTTP(dw, httptest.NewRequest(http.MethodGet, "/oracle/entry?id=o:zhen", nil))
	require.Equal(t, http.StatusOK, dw.Code)
	var detailResp struct {
		Data Entry `json:"data"`
	}
	require.NoError(t, json.Unmarshal(dw.Body.Bytes(), &detailResp))
	require.NotNil(t, detailResp.Data.Gloss)
	require.Equal(t, "卜問也。从卜，貝以爲贄。", detailResp.Data.Gloss.FullText)
	require.Equal(t, "陟盈切", detailResp.Data.Gloss.Fanqie)
	require.Len(t, detailResp.Data.Glosses, 2)
	require.Equal(t, "貞", detailResp.Data.Glosses[0].Char)
	require.Equal(t, "鼎", detailResp.Data.Glosses[1].Char)

	// Prefer Shuowen over Kangxi when an entry has multiple references (e.g. ["翌", "翼"]).
	require.NoError(t, svc.db.Exec(
		`INSERT INTO oracle_entries VALUES ('o:yi','obimd','ref','editorial_reference','yi1','翌','["翌","翼"]',1,20,10,'','','6')`,
	).Error)
	require.NoError(t, svc.db.Exec(`
INSERT INTO oracle_glosses (char, gloss, full_text, pinyin, source, license) VALUES
('翌', '與職切。', '與職切。明日也。', 'yì', 'kangxi', 'CC0-1.0'),
('翼', '翄也。从飛異聲。', '翄也。从飛異聲。', 'yì', 'shuowen', 'Apache-2.0')
`).Error)
	yiEntries, err := svc.List(t.Context(), Filter{Query: "o:yi"})
	require.NoError(t, err)
	require.Len(t, yiEntries.Items, 1)
	require.NotNil(t, yiEntries.Items[0].Gloss)
	require.Equal(t, "翼", yiEntries.Items[0].Gloss.Char)
	require.Equal(t, "shuowen", yiEntries.Items[0].Gloss.Source)
}
