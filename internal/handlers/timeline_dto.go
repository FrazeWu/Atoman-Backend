package handlers

import (
	"encoding/json"
	"fmt"
	"time"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"

	"github.com/google/uuid"
)

func formatSafeISO(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	u := t.UTC()
	y := u.Year()
	if y >= 0 && y <= 9999 {
		return u.Format(time.RFC3339Nano)
	}
	return fmt.Sprintf("-%04d-%02d-%02dT%02d:%02d:%02dZ", -y, int(u.Month()), u.Day(), u.Hour(), u.Minute(), u.Second())
}

func formatSafeISOPtr(t *time.Time) *string {
	if t == nil || t.IsZero() {
		return nil
	}
	s := formatSafeISO(*t)
	return &s
}

func safeRawJSON(raw json.RawMessage, fallback string) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(fallback)
	}
	return raw
}

type personLocationDTO struct {
	model.PersonLocation
	Date    string          `json:"date"`
	EndDate *string         `json:"end_date,omitempty"`
	Sources json.RawMessage `json:"sources,omitempty" swaggertype:"array,object"`
}

func personLocationFromModel(loc model.PersonLocation) personLocationDTO {
	return personLocationDTO{
		PersonLocation: loc,
		Date:           formatSafeISO(loc.Date),
		EndDate:        formatSafeISOPtr(loc.EndDate),
		Sources:        safeRawJSON(loc.SourcesJSON, "[]"),
	}
}

func personLocationsFromModels(locs []model.PersonLocation) []personLocationDTO {
	out := make([]personLocationDTO, 0, len(locs))
	for _, l := range locs {
		out = append(out, personLocationFromModel(l))
	}
	return out
}

type timelineEventDTO struct {
	model.TimelineEvent
	EventDate        string                         `json:"event_date"`
	EndDate          *string                        `json:"end_date,omitempty"`
	Sources          json.RawMessage                `json:"sources,omitempty" swaggertype:"array,object"`
	User             *model.PublicUserDTO           `json:"user,omitempty"`
	CategoryLabel    string                         `json:"category_label,omitempty"`
	DateDisplay      string                         `json:"date_display,omitempty"`
	Place            *model.TimelinePlace           `json:"place,omitempty"`
	Polity           *model.TimelinePolity          `json:"polity,omitempty"`
	AlternativeDates []model.TimelineAlternativeDate `json:"alternative_dates,omitempty"`
	Participants     []TimelineParticipantDTO       `json:"participants,omitempty"`
	OutgoingLinks    []TimelineRelationViewDTO      `json:"outgoing_links,omitempty"`
	IncomingLinks    []TimelineRelationViewDTO      `json:"incoming_links,omitempty"`
	RedirectedFrom   *uuid.UUID                     `json:"redirected_from,omitempty"`
}

type TimelineParticipantDTO struct {
	ID              uuid.UUID `json:"id"`
	ParticipantKind string    `json:"participant_kind"`
	ParticipantID   uuid.UUID `json:"participant_id"`
	Name            string    `json:"name"`
	Role            string    `json:"role"`
}

type TimelineRelationViewDTO struct {
	ID           uuid.UUID `json:"id"`
	SourceID     uuid.UUID `json:"source_event_id"`
	TargetID     uuid.UUID `json:"target_event_id"`
	OtherEventID uuid.UUID `json:"other_event_id"`
	OtherTitle   string    `json:"other_title"`
	OtherYear    int       `json:"other_year"`
	RelationType string    `json:"relation_type"`
	Description  string    `json:"description,omitempty"`
}

func timelineEventFromModel(event model.TimelineEvent) timelineEventDTO {
	hd := timelinecore.HistoricalDate{
		Year:         event.StartYear,
		Month:        event.StartMonth,
		Day:          event.StartDay,
		Season:       event.StartSeason,
		Precision:    event.StartPrecision,
		Circa:        event.StartCirca,
		CalendarText: event.StartCalendarText,
	}
	if hd.Year == 0 && !event.EventDate.IsZero() {
		hd.Year = event.EventDate.Year()
	}
	return timelineEventDTO{
		TimelineEvent: event,
		EventDate:     formatSafeISO(event.EventDate),
		EndDate:       formatSafeISOPtr(event.EndDate),
		Sources:       safeRawJSON(event.SourcesJSON, "[]"),
		User:          model.PublicUserFromUser(event.User),
		CategoryLabel: timelinecore.CategoryLabel(event.Category),
		DateDisplay:   timelinecore.FormatHistoricalDateCN(hd),
	}
}

func timelineEventsFromModels(events []model.TimelineEvent) []timelineEventDTO {
	result := make([]timelineEventDTO, 0, len(events))
	for _, event := range events {
		result = append(result, timelineEventFromModel(event))
	}
	return result
}

type FusedTrajectoryStopDTO struct {
	ID           string  `json:"id"`
	SourceKind   string  `json:"source_kind"` // manual / event
	EventID      string  `json:"event_id,omitempty"`
	PlaceID      string  `json:"place_id,omitempty"`
	PlaceName    string  `json:"place_name"`
	StartYear    int     `json:"start_year"`
	StartSortKey int64   `json:"start_sort_key"`
	DateDisplay  string  `json:"date_display"`
	EndDisplay   string  `json:"end_display,omitempty"`
	AgeAtStop    *int    `json:"age_at_stop,omitempty"`
	Latitude     float64 `json:"latitude"`
	Longitude    float64 `json:"longitude"`
	RouteGeoJSON string  `json:"route_geojson,omitempty"`
	Source       string  `json:"source,omitempty"`
	Note         string  `json:"note,omitempty"`
	Title        string  `json:"title,omitempty"`
}

type timelinePersonDTO struct {
	model.TimelinePerson
	BirthDate          *string                  `json:"birth_date,omitempty"`
	DeathDate          *string                  `json:"death_date,omitempty"`
	Sources            json.RawMessage          `json:"sources,omitempty" swaggertype:"array,object"`
	Locations          []personLocationDTO      `json:"locations,omitempty"`
	User               *model.PublicUserDTO     `json:"user,omitempty"`
	Polity             *model.TimelinePolity    `json:"polity,omitempty"`
	MatchedAlias       string                   `json:"matched_alias,omitempty"`
	RedirectedFrom     *uuid.UUID               `json:"redirected_from,omitempty"`
	ParticipatedEvents []timelineEventDTO       `json:"participated_events,omitempty"`
	Trajectory         []FusedTrajectoryStopDTO `json:"trajectory,omitempty"`
}

func timelinePersonFromModel(person model.TimelinePerson) timelinePersonDTO {
	return timelinePersonDTO{
		TimelinePerson: person,
		BirthDate:      formatSafeISOPtr(person.BirthDate),
		DeathDate:      formatSafeISOPtr(person.DeathDate),
		Sources:        safeRawJSON(person.SourcesJSON, "[]"),
		Locations:      personLocationsFromModels(person.Locations),
		User:           model.PublicUserFromUser(person.User),
	}
}

func timelinePersonsFromModels(persons []model.TimelinePerson) []timelinePersonDTO {
	result := make([]timelinePersonDTO, 0, len(persons))
	for _, person := range persons {
		result = append(result, timelinePersonFromModel(person))
	}
	return result
}

type timelineRevisionDTO struct {
	model.TimelineRevision
	Sources json.RawMessage      `json:"sources,omitempty" swaggertype:"array,object"`
	Editor  *model.PublicUserDTO `json:"editor,omitempty"`
}

func timelineRevisionsFromModels(revisions []model.TimelineRevision) []timelineRevisionDTO {
	result := make([]timelineRevisionDTO, 0, len(revisions))
	for _, revision := range revisions {
		result = append(result, timelineRevisionDTO{
			TimelineRevision: revision,
			Sources:          safeRawJSON(revision.SourcesJSON, "[]"),
			Editor:           model.PublicUserFromUser(revision.Editor),
		})
	}
	return result
}

type TimelineEntityRevisionDTO struct {
	model.TimelineEntityRevision
	Editor     *model.PublicUserDTO `json:"editor,omitempty"`
	KindLabel  string               `json:"kind_label"`
	HasGeoDiff bool                 `json:"has_geo_diff"`
}

type TimelineSourceInput struct {
	Title      string `json:"title" binding:"required"`
	SourceType string `json:"source_type"`
	Volume     string `json:"volume"`
	Quote      string `json:"quote"`
	URL        string `json:"url"`
}

type HistoricalDateInput struct {
	Year         int    `json:"year"`
	Month        *int   `json:"month"`
	Day          *int   `json:"day"`
	Season       string `json:"season"`
	Precision    string `json:"precision"`
	Circa        bool   `json:"circa"`
	CalendarText string `json:"calendar_text"`
}

type AlternativeDateInput struct {
	Label        string                `json:"label"`
	StartYear    int                   `json:"start_year"`
	StartMonth   *int                  `json:"start_month"`
	StartDay     *int                  `json:"start_day"`
	StartSeason  string                `json:"start_season"`
	Precision    string                `json:"precision"`
	Circa        bool                  `json:"circa"`
	CalendarText string                `json:"calendar_text"`
	EndYear      *int                  `json:"end_year"`
	Sources      []TimelineSourceInput `json:"sources"`
}

type TimelineDataResponse struct {
	Data    any    `json:"data"`
	Message string `json:"message,omitempty"`
}

type TimelinePagedListResponse struct {
	Data  any   `json:"data"`
	Total int64 `json:"total"`
	Page  int   `json:"page"`
	Limit int   `json:"limit"`
}

// Legacy alias kept for existing swagger tests/definitions compatibility.
type TimelineRecentChangeItem struct {
	ID            uuid.UUID              `json:"id"`
	EntryType     string                 `json:"entry_type"` // revision / import_batch
	TargetKind    string                 `json:"target_kind"`
	KindLabel     string                 `json:"kind_label"`
	TargetID      uuid.UUID              `json:"target_id"`
	TargetTitle   string                 `json:"target_title"`
	VersionNumber int                    `json:"version_number"`
	EditType      string                 `json:"edit_type"`
	ChangeSummary string                 `json:"change_summary"`
	Sources       json.RawMessage        `json:"sources"`
	Editor        *model.PublicUserDTO   `json:"editor,omitempty"`
	HasGeoDiff    bool                   `json:"has_geo_diff"`
	BeforeGeoJSON string                 `json:"before_geojson,omitempty"`
	AfterGeoJSON  string                 `json:"after_geojson,omitempty"`
	Locked        bool                   `json:"locked"`
	CreatedAt     any                    `json:"created_at"`
}
