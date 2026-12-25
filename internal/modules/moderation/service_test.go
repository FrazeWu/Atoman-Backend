package moderation

import (
	"context"
	"fmt"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type fakeSource struct {
	kind     string
	items    []QueueItem
	resolved []uuid.UUID
}

func (f *fakeSource) Kind() string { return f.kind }
func (f *fakeSource) ListPending(context.Context, Filter) ([]QueueItem, error) {
	return append([]QueueItem(nil), f.items...), nil
}
func (f *fakeSource) CountPending(context.Context) (int64, error) { return int64(len(f.items)), nil }
func (f *fakeSource) Resolve(_ context.Context, _ authctx.CurrentUser, id uuid.UUID, _ ResolveInput) error {
	f.resolved = append(f.resolved, id)
	return nil
}

func item(priority float64, minutesAgo int, n int) QueueItem {
	return QueueItem{
		ReportID: uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", n)), Priority: priority,
		LastReportedAt: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC).Add(-time.Duration(minutesAgo) * time.Minute),
	}
}

func TestQueueMergesSortsAndPaginatesStably(t *testing.T) {
	a := &fakeSource{kind: "alpha", items: []QueueItem{item(1, 5, 1), item(3, 50, 2), item(1, 1, 3)}}
	b := &fakeSource{kind: "beta", items: []QueueItem{item(3, 10, 4), item(1, 5, 5), item(2, 99, 6)}}
	svc := NewService(nil, a, b)

	var order []string
	cursorValue := ""
	for pages := 0; pages < 10; pages++ {
		page, err := svc.Queue(context.Background(), "", "", cursorValue, 2)
		require.NoError(t, err)
		for _, it := range page.Items {
			order = append(order, fmt.Sprintf("%s/%d", it.Kind, int(it.ReportID[15])))
			require.Equal(t, StatusPending, it.Status)
		}
		if page.NextCursor == "" {
			break
		}
		cursorValue = page.NextCursor
	}
	// Priority desc, then newest last report, then kind, then report id.
	require.Equal(t, []string{"beta/4", "alpha/2", "beta/6", "alpha/3", "alpha/1", "beta/5"}, order)
}

func TestQueueFiltersKindAndRejectsBadInput(t *testing.T) {
	a := &fakeSource{kind: "alpha", items: []QueueItem{item(1, 1, 1)}}
	b := &fakeSource{kind: "beta", items: []QueueItem{item(1, 1, 2)}}
	svc := NewService(nil, a, b)

	page, err := svc.Queue(context.Background(), "beta", "pending", "", 0)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, "beta", page.Items[0].Kind)

	_, err = svc.Queue(context.Background(), "nope", "", "", 0)
	require.Error(t, err)
	_, err = svc.Queue(context.Background(), "", "resolved", "", 0)
	require.Error(t, err)
	_, err = svc.Queue(context.Background(), "", "", "not-a-cursor!!", 0)
	require.Error(t, err)

	counts, err := svc.Counts(context.Background())
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"alpha": 1, "beta": 1}, counts)
}

func TestResolveWritesAuditAndRejectsUnknownAction(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.AuditLog{})
	src := &fakeSource{kind: "alpha"}
	svc := NewService(db, src)
	actor := authctx.CurrentUser{ID: uuid.New(), Role: authctx.RoleAdmin}
	reportID := uuid.New()

	require.Error(t, svc.Resolve(context.Background(), actor, "alpha", reportID, ResolveInput{Action: "explode"}))
	require.Error(t, svc.Resolve(context.Background(), actor, "missing", reportID, ResolveInput{Action: ActionReject}))
	require.Empty(t, src.resolved)

	require.NoError(t, svc.Resolve(context.Background(), actor, "alpha", reportID, ResolveInput{Action: ActionHide, Reason: " spam "}))
	require.Equal(t, []uuid.UUID{reportID}, src.resolved)
	var logs []model.AuditLog
	require.NoError(t, db.Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, "moderation.alpha.hide", logs[0].Action)
	require.Equal(t, "spam", logs[0].Reason)
	require.Equal(t, reportID, *logs[0].EntityID)
}
