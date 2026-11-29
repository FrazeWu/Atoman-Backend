package papers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/papersassets"
	"atoman/internal/platform/papersqueue"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var compileKeyRE = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,96}$`)
var compileDigestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// SnapshotPublisher must publish immutable content-addressed manifests.
// A production composition MUST use a previously probed private S3
// publication boundary. No local filesystem store is wired in the API.
type SnapshotPublisher interface {
	PublishSnapshot(context.Context, papersassets.Snapshot) (string, error)
}

// TrustedReleaseReader must check the operator-pinned Ed25519 trust roots.
type TrustedReleaseReader interface {
	LoadRelease(context.Context, string) (papersassets.SignedArchiveRelease, error)
}

// CompileJobs has only owner-scoped methods. The actual PostgreSQL queue
// implements it; the API can never claim a lease or invoke runsc itself.
type CompileJobs interface {
	Submit(context.Context, papersqueue.SubmitInput) (model.PaperCompileJob, error)
	FindByIdempotencyKey(context.Context, uuid.UUID, uuid.UUID, string) (model.PaperCompileJob, bool, error)
	Get(context.Context, uuid.UUID, uuid.UUID) (model.PaperCompileJob, error)
	RequestCancel(context.Context, uuid.UUID, uuid.UUID) (model.PaperCompileJob, error)
	ListForProject(context.Context, uuid.UUID, uuid.UUID, int) ([]model.PaperCompileJob, error)
}

// CompileRuntime is explicit dependency injection for integration testing and
// future reviewed startup. The default NewService(db) never wires this,
// including when ENV or a request header tries to enable a feature.
type CompileRuntime struct {
	Publisher         SnapshotPublisher
	Release           TrustedReleaseReader
	Jobs              CompileJobs
	Results           papersassets.PDFReader
	EnvironmentDigest string // Operator pin; NEVER accepted from HTTP JSON.
	EnableFastPreview bool   // opt-in only after schema, launcher and UI rollout
	EnableXeLaTeX     bool
	EnableLuaLaTeX    bool // Explicit reviewed runtime feature gate, never accepted from HTTP.
}

func (r *CompileRuntime) valid() bool {
	return r != nil && r.Publisher != nil && r.Release != nil && r.Jobs != nil &&
		compileDigestRE.MatchString(r.EnvironmentDigest)
}

// NewServiceWithCompile is NOT called by the production router. An eventual
// reviewed composition root must provision private publishing and signed
// environment readers before deliberately injecting these dependencies.
func NewServiceWithCompile(db *gorm.DB, runtime CompileRuntime) (*Service, error) {
	if db == nil || db.Dialector.Name() != "postgres" || !runtime.valid() {
		return nil, errors.New("papers compile: missing trusted PostgreSQL/publisher/release/queue wiring")
	}
	return &Service{db: db, compile: &runtime}, nil
}

type CompileJobView struct {
	ID              uuid.UUID                        `json:"id"`
	ProjectID       uuid.UUID                        `json:"project_id"`
	SourceRevision  int64                            `json:"source_revision"`
	Compiler        string                           `json:"compiler"`
	CompileMode     string                           `json:"compile_mode"`
	Status          string                           `json:"status"`
	Attempts        int                              `json:"attempts"`
	MaxAttempts     int                              `json:"max_attempts"`
	CancelRequested bool                             `json:"cancel_requested"`
	PDFAvailable    bool                             `json:"pdf_available"`
	FailureCode     string                           `json:"failure_code,omitempty"`
	Diagnostics     []papersassets.CompileDiagnostic `json:"diagnostics,omitempty"`
	CreatedAt       time.Time                        `json:"created_at"`
	StartedAt       *time.Time                       `json:"started_at,omitempty"`
	FinishedAt      *time.Time                       `json:"finished_at,omitempty"`
}

func viewCompile(job model.PaperCompileJob) CompileJobView {
	compiler, _ := papersassets.NormalizeCompiler(job.Compiler)
	mode, _ := papersassets.NormalizeCompileMode(job.CompileMode)
	return CompileJobView{
		ID: job.ID, ProjectID: job.ProjectID, SourceRevision: job.SourceRevision, Compiler: compiler, CompileMode: mode,
		Status: job.Status, Attempts: job.Attempts, MaxAttempts: job.MaxAttempts,
		CancelRequested: job.CancelRequested, FailureCode: job.FailureCode,
		Diagnostics:  papersassets.DecodeCompileDiagnostics(job.DiagnosticsJSON),
		PDFAvailable: job.Status == papersqueue.StatusSucceeded && (papersassets.PDFRef{JobID: job.ID, Epoch: job.LeaseEpoch, Digest: job.PDFDigest, Size: job.PDFSize}).Validate() == nil,
		CreatedAt:    job.CreatedAt, StartedAt: job.StartedAt, FinishedAt: job.FinishedAt,
	}
}

func compileUnavailable() error {
	return apperr.New(http.StatusServiceUnavailable, "papers.compile_disabled",
		"Compile service is not available until the isolated publisher and worker deployment is approved", nil)
}
func compileBackendError(err error) error {
	switch {
	case errors.Is(err, papersqueue.ErrNotAuthorized):
		return apperr.NotFound("papers.compile_not_found", "Compile job not found")
	case errors.Is(err, papersqueue.ErrIdempotency):
		return apperr.Conflict("papers.idempotency_conflict", "Idempotency key was already used for different inputs")
	case errors.Is(err, papersqueue.ErrInvalid):
		return apperr.Conflict("papers.compile_revision_conflict", "The project changed or the compile request is invalid")
	case errors.Is(err, papersqueue.ErrQuota):
		return apperr.New(http.StatusTooManyRequests, "papers.compile_quota_exceeded", "Compile quota reached. Finish pending jobs or try again later.", nil)
	case errors.Is(err, papersqueue.ErrNotReady), errors.Is(err, papersqueue.ErrBlocked):
		return apperr.New(http.StatusServiceUnavailable, "papers.compile_queue_unavailable", "Compile queue unavailable", nil)
	default:
		return apperr.Internal(err)
	}
}

// CompileCapability exposes only whether trusted compile wiring exists.
// Never reveal S3 endpoints, release keys, worker identities or policies.
func (s *Service) CompileCapability(user authctx.CurrentUser, projectID uuid.UUID) (bool, error) {
	if _, err := s.GetProject(user, projectID); err != nil {
		return false, err
	}
	return s.compile != nil && s.compile.valid(), nil
}

// Only advertise explicitly supported engines for the verified operator pin.
// The academic Lua driver is separately gated until its live acceptance.
func (s *Service) fastPreviewEnabled() bool {
	return s.compile != nil && s.compile.valid() && s.compile.EnableFastPreview && (s.compile.EnvironmentDigest == papersassets.AcademicEnvironmentDigest() || s.compile.EnvironmentDigest == papersassets.AcademicCJKEnvironmentDigest())
}
func (s *Service) compileEngines() []string {
	engines := []string{}
	if s.compile == nil || !s.compile.valid() {
		return engines
	}
	engines = append(engines, papersassets.CompilerPDFLaTeX)
	if s.compile.EnableLuaLaTeX && (s.compile.EnvironmentDigest == papersassets.AcademicEnvironmentDigest() || s.compile.EnvironmentDigest == papersassets.AcademicCJKEnvironmentDigest()) {
		engines = append(engines, papersassets.CompilerLuaLaTeX)
	}
	if s.compile.EnableXeLaTeX && s.compile.EnvironmentDigest == papersassets.AcademicCJKEnvironmentDigest() {
		engines = append(engines, papersassets.CompilerXeLaTeX)
	}
	return engines
}

// ownedSnapshot reads all files consistently under a PostgreSQL SHARE lock.
// File writes acquire UPDATE on the same project row, so a compile never
// combines files from different revisions. Publishing happens after COMMIT,
// not while holding any database lock over S3 network I/O.
func (s *Service) ownedSnapshot(ctx context.Context, user authctx.CurrentUser, projectID uuid.UUID, baseRevision int64) (papersassets.Snapshot, error) {
	var snapshot papersassets.Snapshot
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var project model.PaperProject
		err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("id = ? AND owner_id = ? AND deleted_at IS NULL", projectID, user.ID).Take(&project).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperr.NotFound("papers.project_not_found", "Project not found")
		}
		if err != nil {
			return err
		}
		if err := lockInvitationEligibility(tx, user.ID); err != nil {
			return err
		}
		if project.HeadRevision != baseRevision {
			return apperr.Conflict("papers.revision_conflict", "Project changed since compile request")
		}
		// Reject oversized editor projects before loading their full source
		// contents into the web process. A single project may contain up to
		// 100 editor files, but P0 trusted snapshots permit only 64 / 4 MiB.
		var stats struct {
			FileCount  int64
			TotalBytes int64
		}
		if err := tx.Model(&model.PaperFile{}).
			Where("project_id = ? AND deleted_at IS NULL", projectID).
			Select("COUNT(*) AS file_count, COALESCE(SUM(octet_length(content)), 0) AS total_bytes").
			Scan(&stats).Error; err != nil {
			return err
		}
		if stats.FileCount < 1 || stats.FileCount > 64 || stats.TotalBytes > papersassets.MaxSnapshotBytes {
			return apperr.Unprocessable("papers.compile_source_limit", "Trusted compilation supports at most 64 files and 4 MiB of encoded source data")
		}
		var files []model.PaperFile
		if err := tx.Where("project_id = ? AND deleted_at IS NULL", projectID).Order("path ASC").Find(&files).Error; err != nil {
			return err
		}
		snapshot = papersassets.Snapshot{Version: 1, ProjectID: projectID, Revision: project.HeadRevision, Files: make([]papersassets.SourceFile, 0, len(files))}
		mainPath := ""
		for _, f := range files {
			if (f.Kind != "text" && f.Kind != "binary") || hashText(f.Content) != f.SHA256 {
				return apperr.Unprocessable("papers.invalid_compile_input", "Source file integrity verification failed")
			}
			kind := ""
			if f.Kind == "binary" {
				kind = "binary"
			}
			if f.ID == project.MainFileID && f.Kind == "text" {
				mainPath = f.Path
			}
			snapshot.Files = append(snapshot.Files, papersassets.SourceFile{Path: f.Path, Content: f.Content, Kind: kind})
		}
		if err := addCompileEntrypoint(&snapshot, mainPath); err != nil {
			return err
		}
		if snapshot.Validate() != nil {
			return apperr.Unprocessable("papers.unsupported_compile_sources", "Project contains unsupported or oversized source files")
		}
		raw, err := json.Marshal(snapshot)
		if err != nil || len(raw) > papersassets.MaxSnapshotBytes+65536 {
			return apperr.Unprocessable("papers.compile_source_limit", "Serialized project exceeds the compile source limit")
		}

		return nil
	})
	return snapshot, err
}

func (s *Service) SubmitCompile(ctx context.Context, user authctx.CurrentUser, projectID uuid.UUID, baseRevision int64, key, requestedCompiler string) (CompileJobView, error) {
	return s.submitCompile(ctx, user, projectID, baseRevision, key, requestedCompiler, false)
}

// The key is derived exclusively from server-authoritative environment and
// immutable compile inputs. It is scoped by the existing owner/project index.
const automaticCompilePrefix = "auto-v1:"

func automaticCompileKey(revision int64, compiler, environment string) string {
	return fmt.Sprintf("%s%x", automaticCompilePrefix, sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s", revision, compiler, environment))))
}
func (s *Service) submitCompile(ctx context.Context, user authctx.CurrentUser, projectID uuid.UUID, baseRevision int64, key, requestedCompiler string, automatic bool, requestedModes ...string) (CompileJobView, error) {
	if err := s.RequireAccess(user); err != nil {
		return CompileJobView{}, err
	}
	project, err := s.GetProject(user, projectID)
	if err != nil {
		return CompileJobView{}, err
	}
	if s.compile == nil || !s.compile.valid() {
		return CompileJobView{}, compileUnavailable()
	}
	if ctx == nil || baseRevision <= 0 || !compileKeyRE.MatchString(key) || (!automatic && strings.HasPrefix(key, automaticCompilePrefix)) {
		return CompileJobView{}, apperr.BadRequest("papers.invalid_compile_request", "Positive base_revision and valid idempotency_key are required")
	}
	requestedMode := ""
	if len(requestedModes) > 1 {
		return CompileJobView{}, apperr.BadRequest("papers.invalid_compile_mode", "Unknown compile mode")
	}
	if len(requestedModes) == 1 {
		requestedMode = requestedModes[0]
	}
	mode, validMode := papersassets.NormalizeCompileMode(requestedMode)
	if !validMode {
		return CompileJobView{}, apperr.BadRequest("papers.invalid_compile_mode", "Unknown compile mode")
	}
	if mode == papersassets.CompileModeFast && !s.fastPreviewEnabled() {
		return CompileJobView{}, apperr.BadRequest("papers.fast_preview_unavailable", "Fast preview is not enabled")
	}
	compiler, ok := papersassets.NormalizeCompiler(requestedCompiler)
	if !ok {
		return CompileJobView{}, apperr.BadRequest("papers.invalid_compiler", "Unknown compiler")
	}
	allowed := false
	for _, engine := range s.compileEngines() {
		if engine == compiler {
			allowed = true
		}
	}
	if !allowed {
		return CompileJobView{}, apperr.BadRequest("papers.compiler_unavailable", "Compiler is not approved for the current environment")
	}
	priority := papersqueue.PriorityManual
	if automatic {
		// Unlike manual HTTP retries, background requests may never revive an
		// older revision. A new source revision gets a new automatic identity.
		if project.HeadRevision != baseRevision {
			return CompileJobView{}, apperr.Conflict("papers.revision_conflict", "Project changed since compile request")
		}
		priority = papersqueue.PriorityAuto
		key = automaticCompileKey(baseRevision, compiler, s.compile.EnvironmentDigest)
		if mode == papersassets.CompileModeFast {
			key = automaticCompileKey(baseRevision, compiler+":fast", s.compile.EnvironmentDigest)
		}
	}
	// Repeated accepted HTTP requests are safe even if the project changed
	// after the initial submission. A key cannot be reused with a new revision.
	previous, exists, err := s.compile.Jobs.FindByIdempotencyKey(ctx, user.ID, projectID, key)
	if err != nil {
		return CompileJobView{}, compileBackendError(err)
	}
	if exists {
		previousCompiler, validCompiler := papersassets.NormalizeCompiler(previous.Compiler)
		previousMode, validMode := papersassets.NormalizeCompileMode(previous.CompileMode)
		if !validMode || previousMode != mode || !validCompiler || previousCompiler != compiler || previous.SourceRevision != baseRevision || previous.Priority != priority ||
			previous.EnvironmentDigest != s.compile.EnvironmentDigest {
			return CompileJobView{}, apperr.Conflict("papers.idempotency_conflict", "Key was already accepted for a different compile")
		}
		if !automatic {
			return viewCompile(previous), nil
		}
	}
	// A current active job or a verified PDF from a manual request is also
	// useful to automatic preview. No source publication or quota is needed.
	// Manual requests intentionally retain their force-recompile semantics.
	if automatic {
		if reuse, ok := s.compile.Jobs.(interface {
			FindReusableCompileMode(context.Context, uuid.UUID, uuid.UUID, int64, string, string, string) (model.PaperCompileJob, bool, error)
		}); ok {
			prior, found, e := reuse.FindReusableCompileMode(ctx, user.ID, projectID, baseRevision, compiler, s.compile.EnvironmentDigest, mode)
			if e != nil {
				return CompileJobView{}, compileBackendError(e)
			}
			if found {
				current, e := s.GetProject(user, projectID)
				if e != nil {
					return CompileJobView{}, e
				}
				if current.HeadRevision != baseRevision {
					return CompileJobView{}, apperr.Conflict("papers.revision_conflict", "Project changed since compile request")
				}
				return viewCompile(prior), nil
			}
		}
		// If this revision was already attempted automatically, reuse that
		// terminal status instead of repeatedly submitting a broken source.
		// A later successful manual job takes precedence above.
		if exists {
			current, e := s.GetProject(user, projectID)
			if e != nil {
				return CompileJobView{}, e
			}
			if current.HeadRevision != baseRevision {
				return CompileJobView{}, apperr.Conflict("papers.revision_conflict", "Project changed since compile request")
			}
			return viewCompile(previous), nil
		}
	}
	// Early quota rejection avoids unnecessary immutable source publications.
	// The actual queue enforces the same rule again inside its transaction.
	if admission, ok := s.compile.Jobs.(interface {
		CheckAdmission(context.Context, uuid.UUID) error
	}); ok {
		if err := admission.CheckAdmission(ctx, user.ID); err != nil {
			return CompileJobView{}, compileBackendError(err)
		}
	}
	snapshot, err := s.ownedSnapshot(ctx, user, projectID, baseRevision)
	if err != nil {
		return CompileJobView{}, err
	}
	if compiler != papersassets.CompilerPDFLaTeX {
		snapshot.Compiler = compiler
	}
	if mode == papersassets.CompileModeFast {
		snapshot.CompileMode = mode
		snapshot.Version = 2
	}
	sort.Slice(snapshot.Files, func(i, j int) bool { return snapshot.Files[i].Path < snapshot.Files[j].Path })
	canonicalJSON, err := json.Marshal(snapshot)
	if err != nil {
		return CompileJobView{}, apperr.Internal(err)
	}
	expectedDigest := papersassets.HashBytes(canonicalJSON)
	// Only the operator-pinned, actually signed environment may be used.
	release, err := s.compile.Release.LoadRelease(ctx, s.compile.EnvironmentDigest)
	if err != nil {
		return CompileJobView{}, apperr.New(http.StatusServiceUnavailable,
			"papers.trusted_environment_unavailable", "Approved TeX environment is unavailable", nil)
	}
	if release.Claim.EnvironmentDigest != s.compile.EnvironmentDigest ||
		release.Claim.Environment.Validate() != nil {
		return CompileJobView{}, apperr.New(http.StatusServiceUnavailable,
			"papers.trusted_environment_invalid", "Approved TeX environment failed verification", nil)
	}
	if !release.Claim.Environment.SupportsCompiler(compiler) || (mode == papersassets.CompileModeFast && !release.Claim.Environment.SupportsFastPreview()) {
		return CompileJobView{}, apperr.BadRequest("papers.compiler_unavailable", "Compiler is not available in the verified release")
	}
	pubCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	digest, err := s.compile.Publisher.PublishSnapshot(pubCtx, snapshot)
	if err != nil {
		return CompileJobView{}, apperr.New(http.StatusServiceUnavailable,
			"papers.snapshot_publication_unavailable", "Could not publish immutable source snapshot", nil)
	}
	if !compileDigestRE.MatchString(digest) || digest != expectedDigest {
		return CompileJobView{}, apperr.Internal(fmt.Errorf("publisher returned non-canonical or mismatched snapshot digest"))
	}
	// Account or invitation may have changed during external publication.
	if _, err := s.GetProject(user, projectID); err != nil {
		return CompileJobView{}, err
	}
	job, err := s.compile.Jobs.Submit(ctx, papersqueue.SubmitInput{
		OwnerID: user.ID, ProjectID: projectID, SourceRevision: snapshot.Revision,
		SnapshotDigest: digest, EnvironmentDigest: s.compile.EnvironmentDigest,
		MainFile: "main.tex", Compiler: compiler, CompileMode: mode, IdempotencyKey: key, Priority: priority, MaxAttempts: 2,
	})
	if err != nil {
		return CompileJobView{}, compileBackendError(err)
	}
	return viewCompile(job), nil
}

func (s *Service) CompileStatus(ctx context.Context, user authctx.CurrentUser, projectID, jobID uuid.UUID) (CompileJobView, error) {
	if _, err := s.GetProject(user, projectID); err != nil {
		return CompileJobView{}, err
	}
	if s.compile == nil || !s.compile.valid() {
		return CompileJobView{}, compileUnavailable()
	}
	job, err := s.compile.Jobs.Get(ctx, user.ID, jobID)
	if err != nil {
		return CompileJobView{}, compileBackendError(err)
	}
	if job.ProjectID != projectID {
		return CompileJobView{}, apperr.NotFound("papers.compile_not_found", "Compile job not found")
	}
	return viewCompile(job), nil
}

func (s *Service) CompileHistory(ctx context.Context, user authctx.CurrentUser, projectID uuid.UUID) ([]CompileJobView, error) {
	return s.compileHistory(ctx, user, projectID, false)
}
func (s *Service) compileHistory(ctx context.Context, user authctx.CurrentUser, projectID uuid.UUID, includePreview bool) ([]CompileJobView, error) {
	if _, err := s.GetProject(user, projectID); err != nil {
		return nil, err
	}
	if s.compile == nil || !s.compile.valid() {
		return nil, compileUnavailable()
	}
	var jobs []model.PaperCompileJob
	var err error
	if includePreview {
		if q, ok := s.compile.Jobs.(interface {
			ListForProjectWithPreview(context.Context, uuid.UUID, uuid.UUID, int, bool) ([]model.PaperCompileJob, error)
		}); ok {
			jobs, err = q.ListForProjectWithPreview(ctx, user.ID, projectID, 10, true)
		} else {
			jobs, err = s.compile.Jobs.ListForProject(ctx, user.ID, projectID, 10)
		}
	} else {
		jobs, err = s.compile.Jobs.ListForProject(ctx, user.ID, projectID, 10)
	}
	if err != nil {
		return nil, compileBackendError(err)
	}
	result := make([]CompileJobView, 0, len(jobs))
	for _, job := range jobs {
		result = append(result, viewCompile(job))
	}
	return result, nil
}

func (s *Service) CancelCompile(ctx context.Context, user authctx.CurrentUser, projectID, jobID uuid.UUID) (CompileJobView, error) {
	if _, err := s.CompileStatus(ctx, user, projectID, jobID); err != nil {
		return CompileJobView{}, err
	}
	job, err := s.compile.Jobs.RequestCancel(ctx, user.ID, jobID)
	if err != nil {
		return CompileJobView{}, compileBackendError(err)
	}
	return viewCompile(job), nil
}

// latestSharedPDF is deliberately narrower than compilation history: sharing
// exposes only the latest successful verified artifact, not older outputs,
// diagnostics, source maps, queue controls, or caller-supplied object keys.
func (s *Service) latestSharedPDF(ctx context.Context, user authctx.CurrentUser, pid uuid.UUID) (model.PaperCompileJob, error) {
	var job model.PaperCompileJob
	if err := s.RequireAccess(user); err != nil {
		return job, err
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		project, err := s.lockAccessible(tx, user, pid, false)
		if err != nil {
			return err
		}
		if err := lockInvitationEligibility(tx, user.ID); err != nil {
			return err
		}
		if s.compile == nil || !s.compile.valid() || s.compile.Results == nil {
			return nil
		}
		err = tx.Where("owner_id=? AND project_id=? AND compile_mode='full' AND status=? AND lease_epoch>0 AND pdf_size>=8 AND pdf_size<=? AND pdf_digest ~ ?", project.OwnerID, pid, papersqueue.StatusSucceeded, papersassets.MaxPDFBytes, "^sha256:[a-f0-9]{64}$").Order("created_at DESC,id DESC").Take(&job).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	})
	return job, err
}

func (s *Service) SharedPreview(ctx context.Context, user authctx.CurrentUser, pid uuid.UUID) (*CompileJobView, error) {
	job, err := s.latestSharedPDF(ctx, user, pid)
	if err != nil {
		return nil, err
	}
	if job.ID == uuid.Nil {
		return nil, nil
	}
	view := viewCompile(job)
	view.Diagnostics = nil
	view.FailureCode = ""
	return &view, nil
}

// CompilePDF retrieves an immutable fenced result. Owners retain access to
// their verified history; current project members can read only the latest
// verified artifact. All reads recheck authorization after storage IO.
func (s *Service) CompilePDF(ctx context.Context, user authctx.CurrentUser, projectID, jobID uuid.UUID) ([]byte, error) {
	raw, _, err := s.compilePDFWithMode(ctx, user, projectID, jobID)
	return raw, err
}
func (s *Service) compilePDFWithMode(ctx context.Context, user authctx.CurrentUser, projectID, jobID uuid.UUID) ([]byte, string, error) {
	project, err := s.ReadProject(user, projectID)
	if err != nil {
		return nil, "", err
	}
	if s.compile == nil || !s.compile.valid() {
		return nil, "", compileUnavailable()
	}
	var job model.PaperCompileJob
	if project.AccessRole == RoleProjectOwner {
		job, err = s.compile.Jobs.Get(ctx, user.ID, jobID)
		if err != nil {
			return nil, "", compileBackendError(err)
		}
	} else {
		job, err = s.latestSharedPDF(ctx, user, projectID)
		if err != nil {
			return nil, "", err
		}
		if job.ID != jobID {
			return nil, "", apperr.NotFound("papers.pdf_not_available", "No shared PDF exists for this compile job")
		}
	}
	if job.ProjectID != projectID {
		return nil, "", apperr.NotFound("papers.compile_not_found", "Compile job not found")
	}
	if s.compile.Results == nil {
		return nil, "", apperr.New(http.StatusServiceUnavailable, "papers.pdf_persistence_pending", "Verified PDF persistence is not configured", nil)
	}
	ref := papersassets.PDFRef{JobID: job.ID, Epoch: job.LeaseEpoch, Digest: job.PDFDigest, Size: job.PDFSize}
	if job.Status != papersqueue.StatusSucceeded || ref.Validate() != nil {
		return nil, "", apperr.NotFound("papers.pdf_not_available", "No verified PDF exists for this compile job")
	}
	bounded, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := s.compile.Results.LoadPDF(bounded, ref)
	if err != nil || int64(len(raw)) != ref.Size || papersassets.HashBytes(raw) != ref.Digest || len(raw) < 8 || string(raw[:5]) != "%PDF-" {
		return nil, "", apperr.New(http.StatusServiceUnavailable, "papers.pdf_integrity_failed", "Verified PDF could not be retrieved", nil)
	}
	current, err := s.ReadProject(user, projectID)
	if err != nil {
		return nil, "", err
	}
	if current.AccessRole != RoleProjectOwner {
		latest, err := s.latestSharedPDF(ctx, user, projectID)
		if err != nil {
			return nil, "", err
		}
		if latest.ID != job.ID || latest.LeaseEpoch != ref.Epoch || latest.PDFDigest != ref.Digest || latest.PDFSize != ref.Size {
			return nil, "", apperr.NotFound("papers.pdf_not_available", "Shared preview has changed")
		}
	}
	mode, valid := papersassets.NormalizeCompileMode(job.CompileMode)
	if !valid {
		return nil, "", apperr.NotFound("papers.pdf_not_available", "Unknown compile mode")
	}
	return raw, mode, nil
}

// CompileSourceMap returns only project-owned metadata bound to a successful
// immutable PDF and its fencing epoch. Old results can lack a map.
func (s *Service) CompileSourceMap(ctx context.Context, user authctx.CurrentUser, projectID, jobID uuid.UUID) ([]byte, error) {
	if _, err := s.GetProject(user, projectID); err != nil {
		return nil, err
	}
	if s.compile == nil || !s.compile.valid() {
		return nil, compileUnavailable()
	}
	job, err := s.compile.Jobs.Get(ctx, user.ID, jobID)
	if err != nil {
		return nil, compileBackendError(err)
	}
	ref := papersassets.PDFRef{JobID: job.ID, Epoch: job.LeaseEpoch, Digest: job.PDFDigest, Size: job.PDFSize}
	missing := apperr.NotFound("papers.source_map_unavailable", "Recompile to generate a source map")
	if job.ProjectID != projectID || job.Status != papersqueue.StatusSucceeded || ref.Validate() != nil {
		return nil, missing
	}
	var m model.PaperCompileSourceMap
	err = s.db.WithContext(ctx).Where("job_id=? AND project_id=? AND epoch=? AND pdf_digest=?", jobID, projectID, job.LeaseEpoch, job.PDFDigest).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, missing
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if papersassets.ValidateSourceMap(m.Data) != nil {
		return nil, missing
	}
	if _, err = s.GetProject(user, projectID); err != nil {
		return nil, err
	}
	return m.Data, nil
}
