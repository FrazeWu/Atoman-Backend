package timeline

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGanZhiAndRegnalConversion(t *testing.T) {
	require.Equal(t, "辛未", GanZhi(-770))
	require.Equal(t, "己丑", GanZhi(-632))
	require.Equal(t, "戊寅", GanZhi(-403))
	require.Equal(t, "庚辰", GanZhi(-221))
	require.Equal(t, "庚申", GanZhi(-1))
	require.Equal(t, "辛酉", GanZhi(1))
	require.Equal(t, "甲辰", GanZhi(2024))

	hits, err := ResolveRegnalQuery("鲁僖公二十八年夏四月")
	require.NoError(t, err)
	require.NotEmpty(t, hits)
	require.Equal(t, -632, hits[0].Year)
	require.Equal(t, "己丑", hits[0].GanZhi)

	var foundJin bool
	for _, m := range hits[0].Matches {
		if m.Polity == "晋" && m.Label == "晋文公五年" {
			foundJin = true
		}
	}
	require.True(t, foundJin)

	zHits, err := ResolveRegnalQuery("周威烈王二十三年")
	require.NoError(t, err)
	require.Equal(t, -403, zHits[0].Year)
	require.Equal(t, "戊寅", zHits[0].GanZhi)
}
