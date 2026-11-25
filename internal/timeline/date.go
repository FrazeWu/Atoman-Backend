package timeline

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

var dateLayouts = []string{
	"2006-01-02T15:04",
	"2006-01-02T15:04:05",
	time.RFC3339,
	"2006-01-02 15:04",
	"2006-01-02",
	"2006-01",
	"2006",
}

// ParseDateTime supports the precision accepted by Timeline editors, including BCE years
// and both `-` and `/` date separators (rejecting year 0).
func ParseDateTime(value string) (time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Time{}, &time.ParseError{Value: value}
	}

	isBCE := false
	work := trimmed
	if strings.HasPrefix(work, "-") {
		isBCE = true
		work = strings.TrimSpace(strings.TrimPrefix(work, "-"))
	} else if strings.HasPrefix(strings.ToUpper(work), "BCE") {
		isBCE = true
		work = strings.TrimSpace(work[3:])
	}

	// Extract date & optional time portion, preserving "--" unknown day/month slots.
	dateOnly := work
	timePart := ""
	if idx := strings.IndexAny(work, "T "); idx > 0 {
		dateOnly = work[:idx]
		timePart = work[idx:]
	}
	var parts []string
	if strings.Contains(dateOnly, "/") {
		parts = strings.Split(dateOnly, "/")
		work = strings.ReplaceAll(dateOnly, "/", "-") + timePart
	} else if strings.HasSuffix(dateOnly, "---") && len(dateOnly) > 3 {
		prefix := strings.TrimSuffix(dateOnly, "---")
		parts = append(strings.Split(prefix, "-"), "--")
	} else {
		parts = strings.Split(dateOnly, "-")
	}
	if len(parts) >= 1 && len(parts) <= 3 {
		yearStr := strings.TrimSpace(parts[0])
		if year, err := strconv.Atoi(yearStr); err == nil {
			if year == 0 {
				return time.Time{}, fmt.Errorf("historical calendar has no year 0: %s", value)
			}
			month := 1
			day := 1
			hasMonth := false
			hasDay := false
			if len(parts) >= 2 && parts[1] != "" && parts[1] != "--" && parts[1] != "00" {
				if m, mErr := strconv.Atoi(parts[1]); mErr == nil {
					month = m
					hasMonth = true
				} else {
					goto layouts
				}
			}
			if len(parts) == 3 && parts[2] != "" && parts[2] != "--" && parts[2] != "00" {
				if d, dErr := strconv.Atoi(parts[2]); dErr == nil {
					day = d
					hasDay = true
				} else {
					goto layouts
				}
			}
			if timePart == "" && (!hasMonth || !hasDay || strings.Contains(work, "--")) {
				if month < 1 || month > 12 || day < 1 || day > 31 {
					return time.Time{}, &time.ParseError{Value: value}
				}
				actualYear := year
				if isBCE {
					actualYear = -year
				}
				t := time.Date(actualYear, time.Month(month), day, 0, 0, 0, 0, time.UTC)
				if int(t.Month()) != month || t.Day() != day {
					return time.Time{}, &time.ParseError{Value: value}
				}
				return t, nil
			}
		}
	}

layouts:
	if sep := strings.Index(work, "-"); sep > 0 {
		if year, err := strconv.Atoi(work[:sep]); err == nil {
			if year == 0 {
				return time.Time{}, fmt.Errorf("historical calendar has no year 0: %s", value)
			}
			padded := fmt.Sprintf("%04d%s", year, work[sep:])
			for _, layout := range dateLayouts {
				if parsed, parseErr := time.Parse(layout, padded); parseErr == nil {
					actualYear := parsed.Year()
					if isBCE {
						actualYear = -actualYear
					}
					return time.Date(actualYear, parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), parsed.Nanosecond(), parsed.Location()), nil
				}
			}
		}
	}

	for _, layout := range dateLayouts {
		if parsed, err := time.Parse(layout, work); err == nil {
			actualYear := parsed.Year()
			if actualYear == 0 {
				return time.Time{}, fmt.Errorf("historical calendar has no year 0: %s", value)
			}
			if isBCE {
				actualYear = -actualYear
			}
			return time.Date(actualYear, parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), parsed.Nanosecond(), parsed.Location()), nil
		}
	}
	return time.Time{}, &time.ParseError{Value: value}
}
