package main

import (
	"context"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"atoman/internal/migrations"
	"atoman/internal/modules/oracle"
	"atoman/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
)

// Uses only the repository's isolated PostgreSQL test schema.
func TestFullCorpusImport(t *testing.T) {
	root := os.Getenv("ORACLE_TEST_CORPUS")
	if root == "" {
		t.Skip("set ORACLE_TEST_CORPUS to the read-only corpus")
	}
	index, e := openRO(filepath.Join(root, "data/oraclegraph_public_catalog_v1.sqlite3"))
	require.NoError(t, e)
	defer index.Close()
	source, e := openRO(filepath.Join(root, "data/oraclegraph.sqlite3"))
	require.NoError(t, e)
	defer source.Close()
	require.NoError(t, checkCounts(index, source))
	var course curriculumDoc
	require.NoError(t, readJSON(filepath.Join(root, "data/oraclegraph_study_curriculum_v1.json"), &course))
	order := map[string]int{}
	for i, x := range course.Items {
		order[x.ID] = i + 1
	}
	candidates, e := research(root, index)
	require.NoError(t, e)
	db := testdb.OpenPostgres(t, "oracle_native")
	require.NoError(t, migrations.RunOracleMigration(db))
	sqlDB, e := db.DB()
	require.NoError(t, e)
	conn, e := sqlDB.Conn(context.Background())
	require.NoError(t, e)
	e = conn.Raw(func(raw any) error {
		return importCorpus(context.Background(), raw.(*stdlib.Conn).Conn(), index, source, order, candidates)
	})
	require.NoError(t, conn.Close())
	require.NoError(t, e)
	svc := oracle.NewService(db, filepath.Join(root, "../raw"))
	ctx := context.Background()
	stats, e := svc.Stats(ctx)
	require.NoError(t, e)
	require.EqualValues(t, 37976, stats["entries"])
	require.EqualValues(t, 260391, stats["samples"])
	for _, q := range []struct {
		filter oracle.Filter
		total  int64
	}{
		{oracle.Filter{Query: "日"}, 3}, {oracle.Filter{Query: "H2"}, 7}, {oracle.Filter{Query: "p6uj"}, 1},
		{oracle.Filter{Query: "%"}, 0}, {oracle.Filter{Stage: "intro"}, 13}, {oracle.Filter{Stage: "essential"}, 120}, {oracle.Filter{Stage: "frequent"}, 500},
	} {
		p, e := svc.List(ctx, q.filter)
		require.NoError(t, e)
		require.Equal(t, q.total, p.Total, q.filter)
	}
	entries, e := svc.List(ctx, oracle.Filter{Stage: "intro", Limit: 13})
	require.NoError(t, e)
	require.Len(t, entries.Items, 13)
	for _, entry := range entries.Items {
		image, _, _, e := svc.Image(ctx, entry.ID, 0, "rubbing", "thumb", false)
		require.NoError(t, e, entry.ID)
		require.Greater(t, len(image), 100)
	}
	id := entries.Items[0].ID
	samples, e := svc.Samples(ctx, id, 1, 12)
	require.NoError(t, e)
	require.NotEmpty(t, samples.Items)
	ins, e := svc.Inscription(ctx, id, 0)
	require.NoError(t, e)
	require.NotEmpty(t, ins["tokens"])
	image, _, _, e := svc.Image(ctx, id, 0, "facsimile", "large", true)
	require.NoError(t, e)
	require.Greater(t, len(image), 100)
	hust, e := svc.List(ctx, oracle.Filter{Origin: "hust", Limit: 10})
	require.NoError(t, e)
	for _, item := range hust.Items {
		image, _, _, e := svc.Image(ctx, item.ID, 0, "preview", "thumb", false)
		require.NoError(t, e, item.ID)
		require.Greater(t, len(image), 100)
	}
	researchRows, e := svc.Research(ctx)
	require.NoError(t, e)
	require.Len(t, researchRows, 30)
	count := 0
	for _, r := range researchRows {
		var v struct {
			ID    string `json:"id"`
			Pairs []struct {
				ComparisonID      string `json:"comparison_id"`
				TargetOrdinal     int    `json:"target_ordinal"`
				ComparisonOrdinal int    `json:"comparison_ordinal"`
			} `json:"pairs"`
		}
		require.NoError(t, json.Unmarshal(r, &v))
		for _, p := range v.Pairs {
			count++
			for _, pair := range []struct {
				id string
				n  int
			}{{v.ID, p.TargetOrdinal}, {p.ComparisonID, p.ComparisonOrdinal}} {
				var n int64
				require.NoError(t, db.Table("oracle_samples").Where("entry_id=? AND ordinal=?", pair.id, pair.n).Count(&n).Error)
				require.EqualValues(t, 1, n)
			}
		}
	}
	require.Equal(t, 64, count)
	a, b := uuid.New(), uuid.New()
	p, e := svc.GetProfile(ctx, a)
	require.NoError(t, e)
	require.Zero(t, p.Revision)
	p, e = svc.PutProfile(ctx, a, 0, json.RawMessage(`{"format":"oraclegraph-study-v2","learned":[],"favorites":[],"notes":{"o:abc":"test"},"reviews":{},"dossiers":{}}`))
	require.NoError(t, e)
	require.EqualValues(t, 1, p.Revision)
	_, e = svc.PutProfile(ctx, a, 0, p.Payload)
	require.Error(t, e)
	other, e := svc.GetProfile(ctx, b)
	require.NoError(t, e)
	require.Zero(t, other.Revision)
	require.NotContains(t, string(other.Payload), "test")
	t.Log("full corpus, source images, curriculum, evidence pairs and isolated account revision checks passed")
	if frontend := os.Getenv("ORACLE_TEST_FRONTEND"); frontend != "" {
		gin.SetMode(gin.TestMode)
		router := gin.New()
		oracle.RegisterRoutes(router.Group("/api/v1/oracle"), svc)
		server := httptest.NewServer(router)
		defer server.Close()
		cmd := exec.Command("node", "tests/e2e/oracle/native-acceptance.mjs")
		cmd.Dir = frontend
		cmd.Env = append(os.Environ(), "ORACLE_TEST_API="+server.URL)
		out, err := cmd.CombinedOutput()
		t.Log(string(out))
		require.NoError(t, err)
	}
}
