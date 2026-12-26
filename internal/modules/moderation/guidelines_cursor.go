package moderation

import (
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

func formatLogCursor(at time.Time, id uuid.UUID) string {
	return strconv.FormatInt(at.UnixNano(), 10) + "_" + id.String()
}

func parseLogCursor(raw string) (time.Time, uuid.UUID, bool) {
	left, right, ok := strings.Cut(raw, "_")
	if !ok {
		return time.Time{}, uuid.Nil, false
	}
	nanos, err := strconv.ParseInt(left, 10, 64)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	id, err := uuid.Parse(right)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	return time.Unix(0, nanos).UTC(), id, true
}
