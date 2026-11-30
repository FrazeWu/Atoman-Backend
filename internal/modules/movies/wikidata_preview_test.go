package movies

import (
	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"bufio"
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"os"
	"testing"
)

// Explicit opt-in: writes only to the named local disposable Docker database.
// It never reads production configuration, and the importer fixture cannot log in.
func TestWikidataLocalPreview(t *testing.T) {
	path := os.Getenv("MOVIES_LOCAL_PREVIEW_SEED")
	if path == "" {
		t.Skip("set MOVIES_LOCAL_PREVIEW_SEED to populate dedicated local preview database")
	}
	db, err := gorm.Open(postgres.Open("postgres://atoman_test:atoman_test@127.0.0.1:55432/atoman_movies_preview?sslmode=disable"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	var database string
	require.NoError(t, db.Raw("SELECT current_database()").Scan(&database).Error)
	require.Equal(t, "atoman_movies_preview", database)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Revision{}, &model.ReputationRun{}, &model.UserReputationSnapshot{}, &model.ContentEntry{}, &model.ContentBlogExtension{}))
	require.NoError(t, migrations.RunMoviesCatalogMigration(db))
	uid := uuid.NewSHA1(uuid.NameSpaceURL, []byte("atoman-movies-local-preview"))
	u := model.User{UUID: uid, Username: "movies-preview-import", Email: "movies-preview@example.test", Password: "!disabled-preview-fixture!", Role: "admin", IsActive: true}
	require.NoError(t, db.Where("uuid = ?", uid).FirstOrCreate(&u).Error)
	svc := NewService(db)
	actor := authctx.CurrentUser{ID: uid, Username: u.Username, Role: u.Role}
	fp, err := os.Open(path)
	require.NoError(t, err)
	defer fp.Close()
	scanner := bufio.NewScanner(fp)
	scanner.Buffer(make([]byte, 65536), 2<<20)
	seen := map[uuid.UUID]bool{}
	var rows, created, existing int
	for scanner.Scan() {
		var r WikidataSeed
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &r))
		id, isNew, err := svc.ImportWikidata(context.Background(), r, actor)
		require.NoError(t, err, "qid=%s title=%s", r.QID, r.Title)
		require.False(t, seen[id], "duplicate input work %s", r.QID)
		seen[id] = true
		rows++
		if isNew {
			created++
		} else {
			existing++
		}
	}
	require.NoError(t, scanner.Err())
	require.Positive(t, rows)
	t.Logf("seed rows=%d created=%d existing=%d", rows, created, existing)
}
