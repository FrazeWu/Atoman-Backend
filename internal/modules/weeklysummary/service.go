package weeklysummary

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"atoman/internal/model"
	"atoman/internal/modules/notification"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	maxListItems       = 20
	maxPreviewItems    = 5
	maxReferenceScan   = 500
	maxSnippetRunes    = 40
	targetTypePost     = "post"
	targetTypeThread   = "thread"
	targetTypeNote     = "short_note"
	targetTypeDebate   = "debate"
	sourceTypeComment  = "comment"
	sourceTypeDebateEn = "debate_entry"
)

var mentionTypes = []string{"comment_mention", "forum_mention", "content_mention"}

type Service struct {
	db  *gorm.DB
	now func() time.Time
}

func NewService(db *gorm.DB) *Service { return &Service{db: db, now: time.Now} }

type TopicActivity struct {
	TopicID      uuid.UUID `json:"topic_id"`
	Title        string    `json:"title"`
	NewReplies   int64     `json:"new_replies"`
	LastActiveAt time.Time `json:"last_active_at"`
}

type DebateActivity struct {
	DebateID          uuid.UUID `json:"debate_id"`
	Title             string    `json:"title"`
	NewEntries        int64     `json:"new_entries"`
	NewChallenges     int64     `json:"new_challenges"`
	ConclusionChanged bool      `json:"conclusion_changed"`
	Conclusion        string    `json:"conclusion,omitempty"`
}

type MentionSummary struct {
	Count int64                          `json:"count"`
	Items []notification.NotificationDTO `json:"items"`
}

type CitedContent struct {
	TargetType  string    `json:"target_type"`
	TargetID    uuid.UUID `json:"target_id"`
	Title       string    `json:"title"`
	Count       int64     `json:"count"`
	LastCitedAt time.Time `json:"last_cited_at"`
}

type CitationSummary struct {
	Count int64          `json:"count"`
	Items []CitedContent `json:"items"`
}

type Summary struct {
	Week      string           `json:"week"`
	Start     time.Time        `json:"start"`
	End       time.Time        `json:"end"`
	Complete  bool             `json:"complete"`
	PrevWeek  string           `json:"prev_week,omitempty"`
	NextWeek  string           `json:"next_week,omitempty"`
	Topics    []TopicActivity  `json:"topics"`
	Debates   []DebateActivity `json:"debates"`
	Mentions  MentionSummary   `json:"mentions"`
	Citations CitationSummary  `json:"citations"`
	Empty     bool             `json:"empty"`
}

// Get builds the weekly summary for one user. Every query is scoped to that user and the week.
func (s *Service) Get(user authctx.CurrentUser, weekParam string) (Summary, error) {
	if user.ID == uuid.Nil {
		return Summary{}, apperr.Unauthorized("Login required")
	}
	window, err := ResolveWindow(s.now(), strings.TrimSpace(weekParam))
	if err != nil {
		return Summary{}, err
	}
	summary := Summary{
		Week: window.Key, Start: window.Start, End: window.End, Complete: window.Complete,
		PrevWeek: window.PrevKey, NextWeek: window.NextKey,
	}
	if summary.Topics, err = s.topicActivity(user.ID, window); err != nil {
		return Summary{}, err
	}
	if summary.Debates, err = s.debateActivity(user.ID, window); err != nil {
		return Summary{}, err
	}
	if summary.Mentions, err = s.mentions(user.ID, window); err != nil {
		return Summary{}, err
	}
	if summary.Citations, err = s.citations(user.ID, window); err != nil {
		return Summary{}, err
	}
	summary.Empty = len(summary.Topics) == 0 && len(summary.Debates) == 0 &&
		summary.Mentions.Count == 0 && summary.Citations.Count == 0
	return summary, nil
}

func (s *Service) topicActivity(userID uuid.UUID, w Window) ([]TopicActivity, error) {
	items := []TopicActivity{}
	err := s.db.Raw(`
		SELECT t.id AS topic_id, t.title AS title, COUNT(ce.id) AS new_replies, MAX(ce.created_at) AS last_active_at
		FROM forum_follows ff
		JOIN forum_topics t ON t.id::text = ff.target_key AND t.deleted_at IS NULL
		JOIN discussion_targets dt ON dt.kind = 'forum_topic' AND dt.resource_id = t.id AND dt.deleted_at IS NULL
		JOIN comment_entries ce ON ce.target_id = dt.id AND ce.deleted_at IS NULL AND ce.status = 'active'
			AND ce.author_id <> ? AND ce.created_at >= ? AND ce.created_at < ?
		WHERE ff.user_id = ? AND ff.target_type = 'topic' AND ff.deleted_at IS NULL
		GROUP BY t.id, t.title
		ORDER BY new_replies DESC, last_active_at DESC
		LIMIT ?`, userID, w.Start, w.End, userID, maxListItems).Scan(&items).Error
	return items, err
}

func (s *Service) debateActivity(userID uuid.UUID, w Window) ([]DebateActivity, error) {
	items := []DebateActivity{}
	err := s.db.Raw(`
		SELECT * FROM (
			SELECT d.id AS debate_id, d.title AS title,
				(SELECT COUNT(*) FROM debate_entries e
					WHERE e.debate_id = d.id AND e.deleted_at IS NULL AND e.status = 'active'
						AND e.user_id <> ? AND e.created_at >= ? AND e.created_at < ?) AS new_entries,
				(SELECT COUNT(*) FROM debate_challenges c
					WHERE c.debate_id = d.id AND c.deleted_at IS NULL
						AND c.created_by <> ? AND c.created_at >= ? AND c.created_at < ?) AS new_challenges,
				(SELECT ev.direction FROM debate_conclusion_events ev
					WHERE ev.debate_id = d.id AND ev.created_at >= ? AND ev.created_at < ?
					ORDER BY ev.created_at DESC LIMIT 1) AS conclusion
			FROM debate_follows df
			JOIN debates d ON d.id = df.debate_id AND d.deleted_at IS NULL
			WHERE df.user_id = ? AND df.deleted_at IS NULL
		) x
		WHERE x.new_entries > 0 OR x.new_challenges > 0 OR x.conclusion IS NOT NULL
		ORDER BY (x.new_entries + x.new_challenges) DESC, x.title ASC
		LIMIT ?`, userID, w.Start, w.End, userID, w.Start, w.End, w.Start, w.End, userID, maxListItems).Scan(&items).Error
	for i := range items {
		items[i].ConclusionChanged = items[i].Conclusion != ""
	}
	return items, err
}

func (s *Service) mentions(userID uuid.UUID, w Window) (MentionSummary, error) {
	summary := MentionSummary{Items: []notification.NotificationDTO{}}
	base := s.db.Model(&model.Notification{}).
		Where("recipient_id = ? AND type IN ? AND created_at >= ? AND created_at < ?", userID, mentionTypes, w.Start, w.End)
	if err := base.Count(&summary.Count).Error; err != nil || summary.Count == 0 {
		return summary, err
	}
	var rows []model.Notification
	if err := base.Preload("Actor").Order("created_at DESC").Limit(maxPreviewItems).Find(&rows).Error; err != nil {
		return summary, err
	}
	for _, row := range rows {
		summary.Items = append(summary.Items, notification.ToDTO(row))
	}
	return summary, nil
}

type referenceRow struct {
	ID         uuid.UUID
	SourceType string
	SourceID   uuid.UUID
	TargetType string
	TargetID   uuid.UUID
	CreatedAt  time.Time
}

// citations counts how often the user's own posts, forum topics, short notes and debates were
// cited by someone else this week. A source counts once per target however many times it cites it.
func (s *Service) citations(userID uuid.UUID, w Window) (CitationSummary, error) {
	summary := CitationSummary{Items: []CitedContent{}}
	var rows []referenceRow
	err := s.db.Raw(`
		SELECT cr.id, cr.source_type, cr.source_id, cr.target_type, cr.target_id, cr.created_at
		FROM content_references cr
		WHERE cr.deleted_at IS NULL AND cr.created_at >= ? AND cr.created_at < ?
			AND (
				(cr.target_type = 'post' AND EXISTS (SELECT 1 FROM posts p WHERE p.id = cr.target_id AND p.user_id = ? AND p.deleted_at IS NULL))
				OR (cr.target_type = 'thread' AND EXISTS (SELECT 1 FROM forum_topics t WHERE t.id = cr.target_id AND t.user_id = ? AND t.deleted_at IS NULL))
				OR (cr.target_type = 'short_note' AND EXISTS (SELECT 1 FROM short_notes n WHERE n.id = cr.target_id AND n.user_id = ? AND n.deleted_at IS NULL))
				OR (cr.target_type = 'debate' AND EXISTS (SELECT 1 FROM debates d WHERE d.id = cr.target_id AND d.user_id = ? AND d.deleted_at IS NULL))
			)
		ORDER BY cr.created_at DESC
		LIMIT ?`, w.Start, w.End, userID, userID, userID, userID, maxReferenceScan).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return summary, err
	}
	mine, err := s.sourcesAuthoredBy(userID, rows)
	if err != nil {
		return summary, err
	}

	type key struct {
		targetType string
		targetID   uuid.UUID
	}
	type sourceKey struct {
		sourceType string
		sourceID   uuid.UUID
	}
	seen := map[key]map[sourceKey]struct{}{}
	last := map[key]time.Time{}
	for _, row := range rows {
		src := sourceKey{row.SourceType, row.SourceID}
		if _, own := mine[src]; own {
			continue
		}
		k := key{row.TargetType, row.TargetID}
		if seen[k] == nil {
			seen[k] = map[sourceKey]struct{}{}
		}
		seen[k][src] = struct{}{}
		if row.CreatedAt.After(last[k]) {
			last[k] = row.CreatedAt
		}
	}
	cited := make([]CitedContent, 0, len(seen))
	for k, sources := range seen {
		summary.Count += int64(len(sources))
		cited = append(cited, CitedContent{TargetType: k.targetType, TargetID: k.targetID, Count: int64(len(sources)), LastCitedAt: last[k]})
	}
	sort.Slice(cited, func(i, j int) bool {
		if cited[i].Count != cited[j].Count {
			return cited[i].Count > cited[j].Count
		}
		if !cited[i].LastCitedAt.Equal(cited[j].LastCitedAt) {
			return cited[i].LastCitedAt.After(cited[j].LastCitedAt)
		}
		return cited[i].TargetID.String() < cited[j].TargetID.String()
	})
	if len(cited) > maxPreviewItems {
		cited = cited[:maxPreviewItems]
	}
	if err := s.fillTitles(cited); err != nil {
		return summary, err
	}
	summary.Items = cited
	return summary, nil
}

// sourcesAuthoredBy finds which citing sources the user wrote, so self-citations are not counted.
// Source types whose author cannot be looked up cheaply are treated as written by someone else.
func (s *Service) sourcesAuthoredBy(userID uuid.UUID, rows []referenceRow) (map[struct {
	sourceType string
	sourceID   uuid.UUID
}]struct{}, error) {
	type sourceKey = struct {
		sourceType string
		sourceID   uuid.UUID
	}
	ids := map[string][]uuid.UUID{}
	for _, row := range rows {
		ids[row.SourceType] = append(ids[row.SourceType], row.SourceID)
	}
	lookups := []struct{ sourceType, table, column string }{
		{targetTypePost, "posts", "user_id"},
		{targetTypeThread, "forum_topics", "user_id"},
		{targetTypeNote, "short_notes", "user_id"},
		{sourceTypeComment, "comment_entries", "author_id"},
		{sourceTypeDebateEn, "debate_entries", "user_id"},
	}
	mine := map[sourceKey]struct{}{}
	for _, lookup := range lookups {
		sourceIDs := ids[lookup.sourceType]
		if len(sourceIDs) == 0 {
			continue
		}
		var owned []uuid.UUID
		if err := s.db.Table(lookup.table).Where("id IN ? AND "+lookup.column+" = ?", sourceIDs, userID).Pluck("id", &owned).Error; err != nil {
			return nil, err
		}
		for _, id := range owned {
			mine[sourceKey{lookup.sourceType, id}] = struct{}{}
		}
	}
	return mine, nil
}

func (s *Service) fillTitles(items []CitedContent) error {
	byType := map[string][]uuid.UUID{}
	for _, item := range items {
		byType[item.TargetType] = append(byType[item.TargetType], item.TargetID)
	}
	titles := map[uuid.UUID]string{}
	sources := []struct{ targetType, table, column string }{
		{targetTypePost, "posts", "title"},
		{targetTypeThread, "forum_topics", "title"},
		{targetTypeNote, "short_notes", "content"},
		{targetTypeDebate, "debates", "title"},
	}
	for _, source := range sources {
		ids := byType[source.targetType]
		if len(ids) == 0 {
			continue
		}
		var found []struct {
			ID    uuid.UUID
			Title string
		}
		if err := s.db.Table(source.table).Select("id, "+source.column+" AS title").Where("id IN ?", ids).Scan(&found).Error; err != nil {
			return err
		}
		for _, row := range found {
			titles[row.ID] = snippet(row.Title)
		}
	}
	for i := range items {
		items[i].Title = titles[items[i].TargetID]
	}
	return nil
}

func snippet(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > maxSnippetRunes {
		return string([]rune(text)[:maxSnippetRunes]) + "…"
	}
	return text
}
