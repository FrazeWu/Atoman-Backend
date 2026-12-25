package weeklysummary

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func shanghai(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, siteLocation)
}

func TestResolveWindowDefaultsToLastFullWeek(t *testing.T) {
	// Wednesday 2027-01-20 is in ISO week 3, so the last full week is 2027-W02.
	window, err := ResolveWindow(shanghai(2027, time.January, 20, 10, 0), "")
	require.NoError(t, err)
	require.Equal(t, "2027-W02", window.Key)
	require.Equal(t, shanghai(2027, time.January, 11, 0, 0), window.Start)
	require.Equal(t, shanghai(2027, time.January, 18, 0, 0), window.End)
	require.True(t, window.Complete)
	require.Equal(t, "2027-W01", window.PrevKey)
	require.Equal(t, "2027-W03", window.NextKey)
}

func TestResolveWindowCutsWeeksAtMondayMidnightInShanghai(t *testing.T) {
	// Sunday 23:59 still belongs to the week that is ending; Monday 00:00 starts the next one.
	sunday, err := ResolveWindow(shanghai(2027, time.January, 17, 23, 59), "2027-W02")
	require.NoError(t, err)
	require.Equal(t, shanghai(2027, time.January, 11, 0, 0), sunday.Start)
	require.False(t, sunday.Start.Add(7*24*time.Hour).Before(shanghai(2027, time.January, 17, 23, 59)))

	monday, err := ResolveWindow(shanghai(2027, time.January, 18, 0, 0), "")
	require.NoError(t, err)
	require.Equal(t, "2027-W02", monday.Key, "Monday 00:00 makes the previous Monday-Sunday week the default")
	require.Equal(t, shanghai(2027, time.January, 11, 0, 0), monday.Start)
}

func TestResolveWindowCurrentWeekIsIncompleteAndHasNoNext(t *testing.T) {
	window, err := ResolveWindow(shanghai(2027, time.January, 20, 10, 0), "2027-W03")
	require.NoError(t, err)
	require.False(t, window.Complete)
	require.Empty(t, window.NextKey)
	require.Equal(t, "2027-W02", window.PrevKey)
}

func TestResolveWindowAllowsOnlyTheLastEightWeeks(t *testing.T) {
	now := shanghai(2027, time.March, 10, 9, 0) // ISO week 10
	oldest, err := ResolveWindow(now, "2027-W03")
	require.NoError(t, err)
	require.Empty(t, oldest.PrevKey, "no earlier week is offered")
	require.Equal(t, "2027-W04", oldest.NextKey)

	for _, key := range []string{"2027-W02", "2027-W11", "2026-W52"} {
		_, err := ResolveWindow(now, key)
		require.Errorf(t, err, "%s is outside the range", key)
	}
}

func TestResolveWindowRejectsMalformedKeys(t *testing.T) {
	now := shanghai(2027, time.March, 10, 9, 0)
	for _, key := range []string{"2027-3", "2027-W3", "2027W03", "2027-W00", "2027-W54", "2027-w03", "abc", "2027-W03 "} {
		_, err := ResolveWindow(now, key)
		require.Errorf(t, err, "%q must be rejected", key)
	}
	// 2027 has 52 ISO weeks, so W53 is not a real week.
	_, err := ResolveWindow(shanghai(2028, time.January, 5, 9, 0), "2027-W53")
	require.Error(t, err)
}

func TestResolveWindowHandlesISOYearBoundary(t *testing.T) {
	// 2026-12-31 is a Thursday in ISO week 2026-W53, which runs 2026-12-28 to 2027-01-03.
	window, err := ResolveWindow(shanghai(2027, time.January, 6, 9, 0), "")
	require.NoError(t, err)
	require.Equal(t, "2026-W53", window.Key)
	require.Equal(t, shanghai(2026, time.December, 28, 0, 0), window.Start)
	require.Equal(t, shanghai(2027, time.January, 4, 0, 0), window.End)
	require.Equal(t, "2027-W01", window.NextKey)
}
