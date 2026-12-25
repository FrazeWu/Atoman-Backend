package debate

import (
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/reference"

	"github.com/google/uuid"
)

type ListDebatesQuery struct {
	Status   string
	Search   string
	Tag      string
	Page     int
	PageSize int
}

type CreateDebateRequest struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Content     string   `json:"content"`
	Tags        []string `json:"tags"`
}

type SaveWikiRequest struct {
	Title          string    `json:"title"`
	Description    string    `json:"description"`
	Content        string    `json:"content"`
	Tags           []string  `json:"tags"`
	EditSummary    string    `json:"edit_summary"`
	BaseRevisionID uuid.UUID `json:"base_revision"`
}

type RevertRevisionRequest struct {
	BaseRevisionID uuid.UUID `json:"base_revision"`
	EditSummary    string    `json:"edit_summary"`
}

type ReconfirmReferenceRequest struct {
	BaseRevisionID uuid.UUID `json:"base_revision"`
	EditSummary    string    `json:"edit_summary"`
}

type ProtectionRequest struct {
	ProtectionLevel string     `json:"protection_level"`
	Reason          string     `json:"reason"`
	ExpiresAt       *time.Time `json:"expires_at"`
}

type DebateReferenceDTO struct {
	ID        uuid.UUID                    `json:"id"`
	Field     string                       `json:"field"`
	Start     int                          `json:"start"`
	End       int                          `json:"end"`
	Raw       string                       `json:"raw"`
	Target    DebateReferenceTargetDTO     `json:"target"`
	Relation  *DebateReferenceRelationDTO  `json:"relation,omitempty"`
	Challenge *DebateReferenceChallengeDTO `json:"challenge,omitempty"`

	// Kept for internal Go callers while the JSON contract uses Target and Relation.
	ResourceID uuid.UUID  `json:"-"`
	Title      string     `json:"-"`
	Qualifier  string     `json:"-"`
	State      string     `json:"-"`
	RelationID *uuid.UUID `json:"-"`
}

type DebateReferenceChallengeDTO struct {
	ID           uuid.UUID `json:"id"`
	Status       string    `json:"status"`
	ReasonCode   string    `json:"reason_code"`
	UpholdVotes  int       `json:"uphold_votes"`
	DismissVotes int       `json:"dismiss_votes"`
}

type DebateStatsDTO struct {
	ClaimCount           int  `json:"claim_count"`
	ActiveEvidenceCount  int  `json:"active_evidence_count"`
	RebuttalCount        int  `json:"rebuttal_count"`
	VoteCount            int  `json:"vote_count"`
	EvidenceSufficient   int  `json:"evidence_sufficient"`
	EvidencePartial      int  `json:"evidence_partial"`
	EvidenceInsufficient int  `json:"evidence_insufficient"`
	EvidenceWeak         bool `json:"evidence_weak"`
}

type DebateReferenceTargetDTO struct {
	Type        string     `json:"type"`
	ID          uuid.UUID  `json:"id"`
	Label       string     `json:"label,omitempty"`
	Subtitle    string     `json:"subtitle,omitempty"`
	Excerpt     string     `json:"excerpt,omitempty"`
	SourceName  string     `json:"source_name,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	Module      string     `json:"module,omitempty"`
	Path        string     `json:"path,omitempty"`
	Available   bool       `json:"available"`
	// Status is ok, deleted, hidden or forbidden; unavailable targets keep the title and excerpt saved when cited.
	Status  string     `json:"status,omitempty" enums:"ok,deleted,hidden,forbidden"`
	CitedAt *time.Time `json:"cited_at,omitempty"`
}

type DebateReferenceRelationDTO struct {
	ID                  uuid.UUID `json:"id"`
	Stance              string    `json:"stance"`
	State               string    `json:"state"`
	ConclusionEventID   uuid.UUID `json:"conclusion_event_id,omitempty"`
	ConclusionDirection string    `json:"conclusion_direction,omitempty"`
}

type DebateDTO struct {
	model.Debate
	User       *model.PublicUserDTO `json:"user,omitempty"`
	References []DebateReferenceDTO `json:"references"`
	Stats      *DebateStatsDTO      `json:"stats,omitempty"`
}

type DebateListItemDTO struct {
	model.Debate
	User  *model.PublicUserDTO `json:"user,omitempty"`
	Stats *DebateStatsDTO      `json:"stats,omitempty"`
}

type CreateDebateEntryRequest struct {
	ParentID  *uuid.UUID `json:"parent_id"`
	EntryType string     `json:"entry_type"`
	Stance    string     `json:"stance"`
	Title     string     `json:"title"`
	Content   string     `json:"content"`
}

type UpdateDebateEntryRequest struct {
	Stance  string `json:"stance"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type DebateChallengeSummaryDTO struct {
	ID           uuid.UUID `json:"id"`
	Status       string    `json:"status"`
	ReasonCode   string    `json:"reason_code"`
	UpholdVotes  int       `json:"uphold_votes"`
	DismissVotes int       `json:"dismiss_votes"`
}

type DebateEntryDTO struct {
	ID                  uuid.UUID                     `json:"id"`
	DebateID            uuid.UUID                     `json:"debate_id"`
	ParentID            *uuid.UUID                    `json:"parent_id,omitempty"`
	UserID              uuid.UUID                     `json:"user_id"`
	User                *model.PublicUserDTO          `json:"user,omitempty"`
	EntryType           string                        `json:"entry_type"`
	Stance              string                        `json:"stance"`
	Title               string                        `json:"title"`
	Content             string                        `json:"content"`
	Status              string                        `json:"status"`
	RejectedChallengeID *uuid.UUID                    `json:"rejected_challenge_id,omitempty"`
	References          []reference.ResolvedReference `json:"references"`
	OpenChallenge       *DebateChallengeSummaryDTO    `json:"open_challenge,omitempty"`
	CreatedAt           time.Time                     `json:"created_at"`
	UpdatedAt           time.Time                     `json:"updated_at"`
}

type CreateChallengeRequest struct {
	TargetType string    `json:"target_type"`
	TargetID   uuid.UUID `json:"target_id"`
	ReasonCode string    `json:"reason_code"`
	Rationale  string    `json:"rationale"`
}

type VoteChallengeRequest struct {
	Decision string `json:"decision"`
}

type DebateChallengeDTO struct {
	ID               uuid.UUID                     `json:"id"`
	DebateID         uuid.UUID                     `json:"debate_id"`
	TargetType       string                        `json:"target_type"`
	TargetID         uuid.UUID                     `json:"target_id"`
	TargetLabel      string                        `json:"target_label,omitempty"`
	TargetPreview    string                        `json:"target_preview,omitempty"`
	CreatedBy        uuid.UUID                     `json:"created_by"`
	Creator          *model.PublicUserDTO          `json:"creator,omitempty"`
	ReasonCode       string                        `json:"reason_code"`
	Rationale        string                        `json:"rationale"`
	References       []reference.ResolvedReference `json:"references"`
	Status           string                        `json:"status"`
	UpholdVotes      int                           `json:"uphold_votes"`
	DismissVotes     int                           `json:"dismiss_votes"`
	CurrentUserVote  string                        `json:"current_user_vote,omitempty"`
	MinVotes         int                           `json:"min_votes"`
	ThresholdPercent int                           `json:"threshold_percent"`
	ResolvedAt       *time.Time                    `json:"resolved_at,omitempty"`
	CreatedAt        time.Time                     `json:"created_at"`
	UpdatedAt        time.Time                     `json:"updated_at"`
}

type DebateGraphNodeDTO struct {
	model.Debate
	User *model.PublicUserDTO `json:"user,omitempty"`
}

type DebateSnapshot struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Content     string   `json:"content"`
	Tags        []string `json:"tags"`
}

type DebateRevisionDTO struct {
	ID                 uuid.UUID            `json:"id"`
	VersionNumber      int                  `json:"version_number"`
	PreviousRevisionID *uuid.UUID           `json:"previous_revision_id,omitempty"`
	EditorID           uuid.UUID            `json:"editor_id"`
	Editor             *model.PublicUserDTO `json:"editor,omitempty"`
	EditSummary        string               `json:"edit_summary"`
	EditType           string               `json:"edit_type"`
	Status             string               `json:"status"`
	IsCurrent          bool                 `json:"is_current"`
	CreatedAt          time.Time            `json:"created_at"`
	Snapshot           DebateSnapshot       `json:"snapshot"`
	References         []DebateReferenceDTO `json:"references,omitempty"`
}

type RevisionFieldDiff struct {
	Before  any  `json:"before"`
	After   any  `json:"after"`
	Changed bool `json:"changed"`
}

type RevisionDiffDTO struct {
	RevisionID uuid.UUID                    `json:"revision_id"`
	AgainstID  uuid.UUID                    `json:"against_revision_id"`
	Changes    map[string]RevisionFieldDiff `json:"changes"`
}

type DebateGraph struct {
	RootID            uuid.UUID              `json:"root_id"`
	Nodes             []DebateGraphNodeDTO   `json:"nodes"`
	Relations         []model.DebateRelation `json:"relations"`
	ExpandableNodeIDs []uuid.UUID            `json:"expandable_node_ids"`
	HasMore           bool                   `json:"has_more"`
}
