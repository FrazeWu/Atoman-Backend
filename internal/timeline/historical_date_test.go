package timeline

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHistoricalDateNoYearZeroAndSortOrder(t *testing.T) {
	bad := HistoricalDate{Year: 0}
	require.Error(t, bad.Normalize())

	d770 := HistoricalDate{Year: -770, Precision: "year"}
	d632s := HistoricalDate{Year: -632, Season: "summer"}
	m4 := 4
	d632m4 := HistoricalDate{Year: -632, Month: &m4}
	d1bce := HistoricalDate{Year: -1, Precision: "year"}
	d1ce := HistoricalDate{Year: 1, Precision: "year"}
	d2026 := HistoricalDate{Year: 2026, Precision: "year"}

	for _, d := range []*HistoricalDate{&d770, &d632s, &d632m4, &d1bce, &d1ce, &d2026} {
		require.NoError(t, d.Normalize())
	}

	require.Less(t, ComputeSortKey(d770), ComputeSortKey(d632m4))
	require.Less(t, ComputeSortKey(d632m4), ComputeSortKey(d632s))
	require.Less(t, ComputeSortKey(d632s), ComputeSortKey(d1bce))
	require.Less(t, ComputeSortKey(d1bce), ComputeSortKey(d1ce))
	require.Less(t, ComputeSortKey(d1ce), ComputeSortKey(d2026))
	require.Greater(t, ComputeSortKey(d770), int64(0))

	// Span across BCE -> CE must skip year 0 (-1 BCE to 1 CE is 1 year, not 2)
	require.Equal(t, 1, YearsBetween(-1, 1))
	require.Equal(t, 10, YearsBetween(-5, 6))
	age, ok := AgeAtYear(-551, -506)
	require.True(t, ok)
	require.Equal(t, 45, age)
}

func TestHistoricalDateFromLegacyStringAndCategories(t *testing.T) {
	hd, err := HistoricalDateFromLegacyString("-0632/04/--")
	require.NoError(t, err)
	require.Equal(t, -632, hd.Year)
	require.NotNil(t, hd.Month)
	require.Equal(t, 4, *hd.Month)
	require.Nil(t, hd.Day)
	require.Equal(t, "month", hd.Precision)
	require.Equal(t, "前 632 年 4 月", FormatHistoricalDateCN(hd))

	cat, ok := NormalizeCategory("军事战争")
	require.True(t, ok)
	require.Equal(t, CategoryMilitary, cat)
	cat2, ok := NormalizeCategory("diplomacy")
	require.True(t, ok)
	require.Equal(t, CategoryDiplomacy, cat2)
	_, badCat := NormalizeCategory("unknown_category")
	require.False(t, badCat)
}
