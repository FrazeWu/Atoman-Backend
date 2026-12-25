package oracle

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func buildZipArchive(t *testing.T, zipPath string, files map[string][]byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(zipPath), 0o755))
	f, err := os.Create(zipPath)
	require.NoError(t, err)
	defer f.Close()

	zw := zip.NewWriter(f)
	for name, data := range files {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
}

func encodePNG(t *testing.T, im image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, im))
	return buf.Bytes()
}

func setupOracleTestFixture(t *testing.T) (*Service, *gin.Engine) {
	t.Helper()
	root := t.TempDir()

	// Create 2000x2600 plate with a dark rubbing stroke inside bbox (300,400,120,88)
	plate := image.NewRGBA(image.Rect(0, 0, 2000, 2600))
	draw.Draw(plate, plate.Bounds(), image.NewUniform(color.RGBA{R: 250, G: 250, B: 250, A: 255}), image.Point{}, draw.Src)
	draw.Draw(plate, image.Rect(330, 420, 390, 470), image.NewUniform(color.RGBA{R: 15, G: 15, B: 15, A: 255}), image.Point{}, draw.Src)
	platePNG := encodePNG(t, plate)

	// Create transparent-background HUST PNG with black vertical stroke
	hust := image.NewNRGBA(image.Rect(0, 0, 80, 100))
	draw.Draw(hust, image.Rect(35, 15, 45, 85), image.NewUniform(color.NRGBA{R: 0, G: 0, B: 0, A: 255}), image.Point{}, draw.Src)
	hustPNG := encodePNG(t, hust)

	buildZipArchive(t, filepath.Join(root, "OBIMD", "rubbing.zip"), map[string][]byte{"doc1_rub.png": platePNG})
	buildZipArchive(t, filepath.Join(root, "OBIMD", "facsimile.zip"), map[string][]byte{"doc1_fac.png": platePNG})
	buildZipArchive(t, filepath.Join(root, "HUST-OBC", "HUST-OBC.zip"), map[string][]byte{"h1.png": hustPNG})

	db, err := gorm.Open(sqlite.Open(filepath.Join(root, "oracle.db")), &gorm.Config{})
	require.NoError(t, err)
	for _, ddl := range []string{
		`CREATE TABLE oracle_entries (id TEXT PRIMARY KEY, origin TEXT, partition TEXT, status TEXT, label TEXT, display TEXT, reference_json TEXT, image_count INTEGER, occurrence_count INTEGER, document_count INTEGER, note TEXT, search_blob TEXT, course_order INTEGER)`,
		`CREATE TABLE oracle_samples (entry_id TEXT, ordinal INTEGER, member TEXT, token_id TEXT, document_id TEXT, bbox TEXT, rubbing_name TEXT, sentence_id TEXT, source_prefix TEXT)`,
		`CREATE TABLE oracle_documents (document_id TEXT PRIMARY KEY, rubbing_name TEXT, rubbing_path TEXT, facsimile_path TEXT, width INTEGER NOT NULL DEFAULT 0, height INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE oracle_sentences (sentence_id TEXT PRIMARY KEY, document_id TEXT, group_category TEXT, token_count INTEGER)`,
		`CREATE TABLE oracle_tokens (token_id TEXT PRIMARY KEY, sentence_id TEXT, token_index INTEGER, order_number INTEGER, label TEXT, sublabel TEXT, bbox TEXT, reference_json TEXT)`,
		`CREATE TABLE oracle_glosses (char TEXT PRIMARY KEY, gloss TEXT NOT NULL, full_text TEXT NOT NULL, pinyin TEXT NOT NULL DEFAULT '', fanqie TEXT NOT NULL DEFAULT '', radical TEXT NOT NULL DEFAULT '', volume TEXT NOT NULL DEFAULT '', middle_chinese TEXT NOT NULL DEFAULT '', phonology_pos TEXT NOT NULL DEFAULT '', old_chinese TEXT NOT NULL DEFAULT '', variant_of TEXT NOT NULL DEFAULT '', source TEXT NOT NULL, license TEXT NOT NULL)`,
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}

	require.NoError(t, db.Exec(`INSERT INTO oracle_entries VALUES ('o:mu','obimd','ref','editorial_reference','目','目','["目"]',1,1,1,'','','1'), ('o:ri','obimd','ref','editorial_reference','日','日','["日"]',1,1,1,'','','2'), ('h:test','hust','ref','dataset_reference','山','山','["山"]',1,1,1,'','','3')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oracle_documents VALUES ('doc1','H20332','doc1_rub.png','doc1_fac.png',0,0)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oracle_sentences VALUES ('sent1','doc1','賓組',2)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oracle_tokens VALUES ('tok1','sent1',0,0,'目','','300,400,120,88','["目"]'), ('tok2','sent1',1,1,'日','','500,400,100,90','["日"]')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oracle_samples VALUES ('o:mu',0,'','tok1','doc1','300,400,120,88','H20332','sent1','H'), ('o:ri',2,'','tok2','doc1','500,400,100,90','H20332','sent1','H'), ('h:test',0,'h1.png','','','','','','')`).Error)

	svc := NewService(db, root)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterRoutes(r.Group("/oracle"), svc)
	return svc, r
}

func TestTightCropRemovesSquareWhitePadding(t *testing.T) {
	_, r := setupOracleTestFixture(t)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oracle/image?id=o:mu&n=0&kind=rubbing&size=medium", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "2000", w.Header().Get("X-Original-Width"))
	require.Equal(t, "2600", w.Header().Get("X-Original-Height"))
	require.NotEmpty(t, w.Header().Get("X-Crop-X"))
	require.NotEmpty(t, w.Header().Get("X-Crop-Width"))

	img, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes()))
	require.NoError(t, err)
	// Tight crop (120x88 + proportional pad) must stay tight and NOT bloat into a 620x620 white canvas.
	require.Less(t, img.Bounds().Dx(), 220)
	require.Less(t, img.Bounds().Dy(), 200)
	require.Greater(t, img.Bounds().Dx(), img.Bounds().Dy())

	// Confirm the dark stroke in center is intact.
	rCol, _, _, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
	require.Less(t, rCol>>8, uint32(80))
}

func TestTransparentHustPNGFlattensOverWhiteAndSupportsFullContext(t *testing.T) {
	_, r := setupOracleTestFixture(t)

	// HUST transparent PNG corner should become white, not black
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oracle/image?id=h:test&n=0&kind=preview&size=medium", nil))
	require.Equal(t, http.StatusOK, w.Code)
	hustImg, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes()))
	require.NoError(t, err)
	require.Equal(t, 80, hustImg.Bounds().Dx())
	require.Equal(t, 100, hustImg.Bounds().Dy())
	cornerR, _, _, _ := hustImg.At(2, 2).RGBA()
	require.Greater(t, cornerR>>8, uint32(235))

	// Context thumb should stay lightweight (<= 420px) instead of forcing 1600px
	tw := httptest.NewRecorder()
	r.ServeHTTP(tw, httptest.NewRequest(http.MethodGet, "/oracle/context?id=o:mu&n=0&kind=rubbing&size=thumb", nil))
	require.Equal(t, http.StatusOK, tw.Code)
	thumbPlate, err := jpeg.Decode(bytes.NewReader(tw.Body.Bytes()))
	require.NoError(t, err)
	require.LessOrEqual(t, max(thumbPlate.Bounds().Dx(), thumbPlate.Bounds().Dy()), 420)

	// Context supports full high-resolution 2400px plate (not capped to 1600px when size=full)
	cw := httptest.NewRecorder()
	r.ServeHTTP(cw, httptest.NewRequest(http.MethodGet, "/oracle/context?id=o:mu&n=0&kind=facsimile&size=full", nil))
	require.Equal(t, http.StatusOK, cw.Code)
	fullPlate, err := jpeg.Decode(bytes.NewReader(cw.Body.Bytes()))
	require.NoError(t, err)
	require.Equal(t, 2400, max(2400, fullPlate.Bounds().Dy()))
	require.Equal(t, 2400, fullPlate.Bounds().Dy())
}

func TestInscriptionIncludesPlateDimensionsAndTokenEntryLinks(t *testing.T) {
	_, r := setupOracleTestFixture(t)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oracle/inscription?id=o:mu&n=0", nil))
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Data struct {
			DocumentWidth  int `json:"document_width"`
			DocumentHeight int `json:"document_height"`
			Tokens         []struct {
				TokenID       string `json:"token_id"`
				EntryID       string `json:"entry_id"`
				SampleOrdinal int    `json:"sample_ordinal"`
				Selected      bool   `json:"selected"`
			} `json:"tokens"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, 2000, resp.Data.DocumentWidth)
	require.Equal(t, 2600, resp.Data.DocumentHeight)
	require.Len(t, resp.Data.Tokens, 2)
	require.True(t, resp.Data.Tokens[0].Selected)
	require.Equal(t, "o:mu", resp.Data.Tokens[0].EntryID)
	require.False(t, resp.Data.Tokens[1].Selected)
	require.Equal(t, "o:ri", resp.Data.Tokens[1].EntryID)
	require.Equal(t, 2, resp.Data.Tokens[1].SampleOrdinal)
}
