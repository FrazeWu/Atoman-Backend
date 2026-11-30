package movies

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestCatalogFilter(t *testing.T) {
	f, err := normalizeFilter(CatalogFilter{Query: "  Test  ", Kind: "tv", Category: "animation"})
	require.NoError(t, err)
	require.Equal(t, "Test", f.Query)
	require.Equal(t, 20, f.Limit)
	for _, invalid := range []CatalogFilter{{Kind: "episode"}, {Category: "invalid"}, {Limit: 101}, {Offset: -1}} {
		_, err := normalizeFilter(invalid)
		require.Error(t, err)
	}
}

func TestLikePattern(t *testing.T) {
	require.Equal(t, "%a\\%b\\_c\\\\d%", likePattern("a%b_c\\d"))
}
