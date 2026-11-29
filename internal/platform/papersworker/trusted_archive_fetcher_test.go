package papersworker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"atoman/internal/platform/papersassets"
	"atoman/internal/platform/paperssandbox"
	"github.com/stretchr/testify/require"
)

type stubTrustedArchiveFetcher struct {
	path  string
	err   error
	got   string
	calls int
}

func (f *stubTrustedArchiveFetcher) FetchArchive(_ context.Context, envDigest string) (string, error) {
	f.calls++
	f.got = envDigest
	return f.path, f.err
}

func TestP0WorkerFetchesVerifiedArchiveByDBBoundDigest(t *testing.T) {
	f := newFixture(t)
	loader := &stubTrustedArchiveFetcher{path: f.archive}
	// A successful run proves the worker used the signed-cache return path
	// instead of silently falling back to its invalid local archive path.
	f.exec.cfg.ArchivePath = filepath.Join(f.root, "missing-p0-rootfs.tar")
	f.exec.cfg.ArchiveFetcher = loader
	result, err := f.exec.Run(context.Background(), f.claim)
	require.NoError(t, err)
	require.Equal(t, paperssandbox.Completed, result.Status)
	require.True(t, result.CleanupVerified)
	require.Equal(t, f.claim.Job.EnvironmentDigest, loader.got)
	require.Equal(t, 1, loader.calls)
}
func TestP0WorkerDoesNotFallBackWhenSignedCacheFails(t *testing.T) {
	f := newFixture(t)
	denied := errors.New("archive signature rejected")
	loader := &stubTrustedArchiveFetcher{err: denied}
	f.exec.cfg.ArchiveFetcher = loader
	result, err := f.exec.Run(context.Background(), f.claim)
	require.ErrorIs(t, err, denied)
	require.False(t, result.CleanupVerified)
	_, statErr := os.Stat(filepath.Join(f.root, "runs", f.claim.SandboxID))
	require.ErrorIs(t, statErr, os.ErrNotExist)
	require.Equal(t, 1, loader.calls)
}
func TestP0WorkerRejectsUnverifiedSignedCachePath(t *testing.T) {
	f := newFixture(t)
	loader := &stubTrustedArchiveFetcher{path: "relative/unverified.tar"}
	f.exec.cfg.ArchiveFetcher = loader
	result, err := f.exec.Run(context.Background(), f.claim)
	require.ErrorIs(t, err, ErrInvalid)
	require.False(t, result.CleanupVerified)
	loader.path = filepath.Join(t.TempDir(), "bad.tar")
	require.NoError(t, os.WriteFile(loader.path, []byte("wrong hash"), 0600))
	result, err = f.exec.Run(context.Background(), f.claim)
	require.ErrorIs(t, err, papersassets.ErrIntegrity)
	require.False(t, result.CleanupVerified)
}

type verifiedOpenerFunc func(context.Context, string) (*os.File, papersassets.Environment, error)

func (f verifiedOpenerFunc) OpenVerifiedArchive(ctx context.Context, digest string) (*os.File, papersassets.Environment, error) {
	return f(ctx, digest)
}

type rejectRedundantArchiveReader struct {
	papersassets.CompileAssetReader
}

func (r rejectRedundantArchiveReader) VerifyCompileArchive(context.Context, string, string) (papersassets.Environment, error) {
	return papersassets.Environment{}, errors.New("redundant verification")
}

func TestWorkerExtractsVerifiedDescriptorNotReopenedPath(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, os.Chmod(f.archive, 0400))
	env, err := f.store.VerifyCompileArchive(context.Background(), f.claim.Job.EnvironmentDigest, f.archive)
	require.NoError(t, err)
	f.exec.cfg.Store = rejectRedundantArchiveReader{f.store}
	calls := 0
	var opened *os.File
	f.exec.cfg.VerifiedArchive = verifiedOpenerFunc(func(_ context.Context, digest string) (*os.File, papersassets.Environment, error) {
		calls++
		require.Equal(t, f.claim.Job.EnvironmentDigest, digest)
		var err error
		opened, err = os.Open(f.archive)
		require.NoError(t, err)
		require.NoError(t, os.Rename(f.archive, f.archive+".verified"))
		require.NoError(t, os.WriteFile(f.archive, []byte("not a tar"), 0400))
		return opened, env, nil
	})
	result, err := f.exec.Run(context.Background(), f.claim)
	require.NoError(t, err)
	require.Equal(t, paperssandbox.Completed, result.Status)
	require.Equal(t, 1, calls)
	require.DirExists(t, filepath.Join(f.root, "runs", f.claim.SandboxID, "bundle", "rootfs", "usr"))
	_, err = opened.Stat()
	require.Error(t, err, "verified descriptor must be closed after extraction")
}
func TestWorkerVerifiedArchiveFailureDoesNotFallBack(t *testing.T) {
	f := newFixture(t)
	f.exec.cfg.VerifiedArchive = verifiedOpenerFunc(func(context.Context, string) (*os.File, papersassets.Environment, error) {
		return nil, papersassets.Environment{}, papersassets.ErrIntegrity
	})
	_, err := f.exec.Run(context.Background(), f.claim)
	require.ErrorIs(t, err, papersassets.ErrIntegrity)
	require.NoDirExists(t, filepath.Join(f.root, "runs", f.claim.SandboxID))
}
func TestWorkerRejectsWrongEnvironmentAndNonzeroDescriptorOffset(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, os.Chmod(f.archive, 0400))
	env, err := f.store.VerifyCompileArchive(context.Background(), f.claim.Job.EnvironmentDigest, f.archive)
	require.NoError(t, err)
	f.exec.cfg.VerifiedArchive = verifiedOpenerFunc(func(context.Context, string) (*os.File, papersassets.Environment, error) {
		file, err := os.Open(f.archive)
		require.NoError(t, err)
		bad := env
		bad.ArchiveDigest = "sha256:" + strings.Repeat("0", 64)
		return file, bad, nil
	})
	_, err = f.exec.Run(context.Background(), f.claim)
	require.ErrorIs(t, err, ErrInvalid)
	f.exec.cfg.VerifiedArchive = verifiedOpenerFunc(func(context.Context, string) (*os.File, papersassets.Environment, error) {
		file, err := os.Open(f.archive)
		require.NoError(t, err)
		_, err = file.Seek(1, 0)
		require.NoError(t, err)
		return file, env, nil
	})
	_, err = f.exec.Run(context.Background(), f.claim)
	require.ErrorIs(t, err, ErrInvalid)
	require.NoDirExists(t, filepath.Join(f.root, "runs", f.claim.SandboxID))
}

func TestWorkerRejectsFastModeMismatchBeforeArchiveRead(t *testing.T) {
	f := newFixture(t)
	// The v1 source manifest is a complete compile. A fast claim must not
	// reinterpret it even if all other immutable inputs match.
	f.claim.Job.CompileMode = papersassets.CompileModeFast
	called := false
	f.exec.cfg.VerifiedArchive = verifiedOpenerFunc(func(context.Context, string) (*os.File, papersassets.Environment, error) {
		called = true
		return nil, papersassets.Environment{}, papersassets.ErrIntegrity
	})
	_, err := f.exec.Run(context.Background(), f.claim)
	require.ErrorIs(t, err, ErrInvalid)
	require.False(t, called)
	require.NoDirExists(t, filepath.Join(f.root, "runs", f.claim.SandboxID))
	snapshot, err := f.store.LoadSnapshot(f.claim.Job.SnapshotDigest)
	require.NoError(t, err)
	snapshot.Version = 2
	snapshot.CompileMode = papersassets.CompileModeFast
	f.claim.Job.SnapshotDigest, err = f.store.PublishSnapshot(snapshot)
	require.NoError(t, err)
	// A complete claim cannot promote a fast source manifest.
	f.claim.Job.CompileMode = papersassets.CompileModeFull
	_, err = f.exec.Run(context.Background(), f.claim)
	require.ErrorIs(t, err, ErrInvalid)
	require.False(t, called)
}
