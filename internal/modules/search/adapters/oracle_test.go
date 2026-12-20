package adapters

import (
	"context"
	"net/url"
	"testing"

	"atoman/internal/migrations"
	"atoman/internal/modules/search"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestOracleProviderSearchFiltersAndPrivacy(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, migrations.RunOracleMigration(db))
	require.NoError(t, migrations.RunOracleSearchIndexes(db))

	require.NoError(t, db.Exec(`
		INSERT INTO oracle_entries (id, origin, partition, status, label, display, reference_json, image_count, occurrence_count, document_count, note, search_blob, course_order) VALUES
		('o:sun', 'obimd', 'main', 'editorial_reference', '日', '日', '["日"]', 12, 500, 120, '太阳象形，常见卜辞用字。', '日 obimd 太阳象形 常见卜辞', 1),
		('o:eye', 'obimd', 'main', 'editorial_reference', '目', '目', '["目"]', 15, 220, 80, '眼睛象形。', '目 obimd 眼睛象形', 2),
		('h:100', 'hust', 'main', 'dataset_undeciphered', '100%wild_test', '未释甲字', '[]', 3, 40, 10, '含通配符测试。', '100%wild_test 未释甲字 hust 通配符', 0)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oracle_reference_terms (term, entry_id) VALUES ('日', 'o:sun'), ('目', 'o:eye')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oracle_samples (entry_id, ordinal, rubbing_name) VALUES ('o:eye', 0, 'HD123')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO oracle_profiles (user_id, revision, payload) VALUES (?, 1, '{"notes":{"o:sun":"PRIVATE_SECRET_NOTE"}}')`, uuid.New()).Error)

	provider := NewOracleProvider(db)

	// Private scope must be rejected and oracle_profiles must never leak.
	caps := provider.Capabilities(context.Background(), search.Viewer{}, search.ScopeMine)
	require.Empty(t, caps.Types)
	_, err := provider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopeMine, Type: "entry", Query: "PRIVATE_SECRET_NOTE", Limit: 10,
	})
	require.ErrorContains(t, err, "search.invalid_scope")

	// Single-Hanzi lookup via oracle_reference_terms + escaped href/cover URL.
	res, err := provider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "entry", Query: "日", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, *res.Total)
	require.Equal(t, "o:sun", res.Items[0].ID)
	require.Equal(t, "日", res.Items[0].Title)
	require.NotContains(t, res.Items[0].Subtitle, "o:sun")
	require.Equal(t, "/oracle/entry?id="+url.QueryEscape("o:sun")+"&n=0", res.Items[0].Href)
	require.Equal(t, "/api/v1/oracle/image?id="+url.QueryEscape("o:sun")+"&n=0&kind=preview&size=thumb", res.Items[0].CoverURL)

	// Rubbing plate lookup (HD00123 -> HD123).
	plateRes, err := provider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "entry", Query: "HD00123", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, *plateRes.Total)
	require.Equal(t, "o:eye", plateRes.Items[0].ID)

	// LIKE wildcard escaping.
	wildRes, err := provider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "entry", Query: "100%wild_", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, *wildRes.Total)
	require.Equal(t, "h:100", wildRes.Items[0].ID)

	// Secret profile notes must never appear in public search.
	secretRes, err := provider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "entry", Query: "PRIVATE_SECRET_NOTE", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.Zero(t, *secretRes.Total)

	// Filter by origin + stage.
	filterRes, err := provider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "entry", Query: "", Sort: "popular", Limit: 10, ExactTotal: true,
		Filters: map[string][]string{"origin": {"obimd"}, "stage": {"intro"}},
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, *filterRes.Total)
	require.Equal(t, "o:sun", filterRes.Items[0].ID)
}
