package model

import (
	"time"

	"github.com/google/uuid"
)

// PaperAccessGrant is an explicit, fail-closed invite to the private Papers module.
type PaperAccessGrant struct {
	UserID    uuid.UUID  `json:"user_id" gorm:"type:uuid;primaryKey"`
	Status    string     `json:"status" gorm:"type:varchar(24);not null;default:'active'"`
	GrantedBy *uuid.UUID `json:"granted_by,omitempty" gorm:"type:uuid"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func (PaperAccessGrant) TableName() string { return "paper_access_grants" }

type PaperProject struct {
	Base
	OwnerID          uuid.UUID `json:"-" gorm:"type:uuid;not null;index"`
	Name             string    `json:"name" gorm:"type:varchar(160);not null"`
	MainFileID       uuid.UUID `json:"main_file_id" gorm:"type:uuid"`
	HeadRevision     int64     `json:"head_revision" gorm:"not null;default:1"`
	FileManagementV2 bool      `json:"file_management_v2,omitempty" gorm:"-"`
	AccessRole       string    `json:"access_role,omitempty" gorm:"-"`
}

func (PaperProject) TableName() string { return "paper_projects" }

type PaperFile struct {
	Base
	ProjectID           uuid.UUID `json:"-" gorm:"type:uuid;not null;index"`
	Path                string    `json:"path" gorm:"type:varchar(512);not null"`
	Kind                string    `json:"kind" gorm:"type:varchar(24);not null;default:'text'"`
	Content             string    `json:"content" gorm:"type:text;not null"`
	SHA256              string    `json:"sha256" gorm:"type:char(64);not null"`
	Revision            int64     `json:"revision" gorm:"not null;default:1"`
	ProjectHeadRevision int64     `json:"project_head_revision,omitempty" gorm:"-"`
}

func (PaperFile) TableName() string { return "paper_files" }

// PaperFileVersion preserves immutable accepted text versions. AI proposals will
// have their own tables, and must not be inserted here before user acceptance.
type PaperFileVersion struct {
	ID        uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	FileID    uuid.UUID `json:"file_id" gorm:"type:uuid;not null;uniqueIndex:idx_paper_file_versions_file_revision"`
	Revision  int64     `json:"revision" gorm:"not null;uniqueIndex:idx_paper_file_versions_file_revision"`
	Path      string    `json:"path" gorm:"type:varchar(512);not null"`
	Content   string    `json:"content" gorm:"type:text;not null"`
	SHA256    string    `json:"sha256" gorm:"type:char(64);not null"`
	AuthorID  uuid.UUID `json:"-" gorm:"type:uuid;not null"`
	CreatedAt time.Time `json:"created_at"`
}

func (PaperFileVersion) TableName() string { return "paper_file_versions" }

// PaperProjectSnapshot references immutable PaperFileVersion rows, including
// binary resources. It is an owner-private checkpoint, not a compilation job.
type PaperProjectSnapshot struct {
	ID             uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID      uuid.UUID `gorm:"type:uuid;not null;index" json:"-"`
	Name           string    `gorm:"type:varchar(160);not null" json:"name"`
	SourceRevision int64     `gorm:"not null" json:"source_revision"`
	MainFileID     uuid.UUID `gorm:"type:uuid;not null" json:"main_file_id"`
	Manifest       string    `gorm:"type:text;not null" json:"-"`
	FileCount      int       `gorm:"not null" json:"file_count"`
	SourceBytes    int64     `gorm:"not null" json:"source_bytes"`
	Automatic      bool      `gorm:"not null;default:false" json:"automatic"`
	CreatedAt      time.Time `json:"created_at"`
}

func (PaperProjectSnapshot) TableName() string { return "paper_project_snapshots" }

// PaperProjectMember grants access to a particular private project. A member
// must also retain a valid module-level invitation. Ownership remains on the
// project, and is never granted through this table.
type PaperProjectMember struct {
	ProjectID uuid.UUID `gorm:"type:uuid;primaryKey" json:"-"`
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey;index" json:"user_id"`
	Role      string    `gorm:"type:varchar(16);not null" json:"role"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (PaperProjectMember) TableName() string { return "paper_project_members" }

// PaperCollaborativeDocument is a bounded authoritative Yjs checkpoint. Each
// accepted text change is committed to PaperFile and PaperFileVersion in the
// same transaction. An epoch cannot be reused after canonical history changes.
type PaperCollaborativeDocument struct {
	FileID       uuid.UUID `gorm:"type:uuid;primaryKey" json:"-"`
	ProjectID    uuid.UUID `gorm:"type:uuid;not null;index" json:"-"`
	Epoch        uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"-"`
	Sequence     int64     `gorm:"not null" json:"-"`
	FileRevision int64     `gorm:"not null" json:"-"`
	FileSHA256   string    `gorm:"type:char(64);not null" json:"-"`
	Path         string    `gorm:"type:varchar(512);not null" json:"-"`
	State        []byte    `gorm:"type:bytea;not null" json:"-"`
	StateVector  []byte    `gorm:"type:bytea;not null" json:"-"`
	StateSHA256  string    `gorm:"type:char(64);not null" json:"-"`
	VectorSHA256 string    `gorm:"type:char(64);not null" json:"-"`
	CreatedAt    time.Time `json:"-"`
	UpdatedAt    time.Time `json:"-"`
}

func (PaperCollaborativeDocument) TableName() string { return "paper_collaborative_documents" }
