package weeklysummary

import (
	"fmt"
	"regexp"
	"strconv"
	"time"

	"atoman/internal/platform/apperr"
)

// maxWeeksBack is how many full weeks before the current one can still be requested.
const maxWeeksBack = 7

var weekKeyPattern = regexp.MustCompile(`^(\d{4})-W(\d{2})$`)

// siteLocation is the zone weeks are cut in. China has no daylight saving, so a fixed offset is exact.
var siteLocation = func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}()

// Window is one ISO week, Monday 00:00 (inclusive) to the next Monday 00:00 (exclusive).
type Window struct {
	Key      string
	Start    time.Time
	End      time.Time
	PrevKey  string
	NextKey  string
	Complete bool
}

func weekStart(t time.Time) time.Time {
	t = t.In(siteLocation)
	offset := (int(t.Weekday()) + 6) % 7
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, siteLocation)
	return day.AddDate(0, 0, -offset)
}

func weekKey(start time.Time) string {
	year, week := start.In(siteLocation).ISOWeek()
	return fmt.Sprintf("%04d-W%02d", year, week)
}

func parseWeekKey(key string) (time.Time, error) {
	match := weekKeyPattern.FindStringSubmatch(key)
	if match == nil {
		return time.Time{}, fmt.Errorf("invalid week")
	}
	year, _ := strconv.Atoi(match[1])
	week, _ := strconv.Atoi(match[2])
	if week < 1 || week > 53 {
		return time.Time{}, fmt.Errorf("invalid week")
	}
	// January 4th always falls in ISO week 1.
	jan4 := time.Date(year, time.January, 4, 0, 0, 0, 0, siteLocation)
	start := weekStart(jan4).AddDate(0, 0, (week-1)*7)
	if weekKey(start) != key {
		return time.Time{}, fmt.Errorf("invalid week")
	}
	return start, nil
}

// ResolveWindow returns the requested week. An empty key means the last full week.
// Only the current week and the seven before it can be requested.
func ResolveWindow(now time.Time, key string) (Window, error) {
	current := weekStart(now)
	oldest := current.AddDate(0, 0, -7*maxWeeksBack)
	start := current.AddDate(0, 0, -7)
	if key != "" {
		parsed, err := parseWeekKey(key)
		if err != nil {
			return Window{}, apperr.BadRequest("validation.invalid_request", "week must look like 2027-W03")
		}
		start = parsed
	}
	if start.Before(oldest) || start.After(current) {
		return Window{}, apperr.BadRequest("validation.invalid_request", "week is outside the available range")
	}
	window := Window{
		Key:      weekKey(start),
		Start:    start,
		End:      start.AddDate(0, 0, 7),
		Complete: start.Before(current),
	}
	if prev := start.AddDate(0, 0, -7); !prev.Before(oldest) {
		window.PrevKey = weekKey(prev)
	}
	if next := start.AddDate(0, 0, 7); !next.After(current) {
		window.NextKey = weekKey(next)
	}
	return window, nil
}
