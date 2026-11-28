# Papers: signed TeX archive verification and compile performance

## Baseline

The privileged launcher previously fetched a signed release and verified its
cached archive, then independently fetched the release and hashed the same
archive again before extracting it by pathname. The production cache contained
archives of 1,100,430,848, 1,284,185,088 and 1,602,460,160 bytes on 2026-11-28.
The hosting filesystem reports ext2/ext3/ext4 family, so reflink support
cannot be assumed. A low-priority read-only benchmark on the idle production
host hashed the middle-sized archive with Python hashlib in 2.617 s
(468.0 MiB/s). This is a single-pass baseline, not an end-to-end before/after
benchmark of the Go worker. No production service or archive was modified.

## Implemented

* On every compilation, the pinned signed registry checks the exact environment
  and the private cache returns a fully hashed, read-only, rewound descriptor.
* On warm hits there is one manifest fetch and one full archive digest read.
  On cold downloads, both the incoming bytes and the installed descriptor
  are checked. No cached digest attestation substitutes for fresh verification.
* The launcher checks descriptor type, size, mode, access flags, offset and
  environment identity. Tar receives the already-verified descriptor as stdin.
  The caller closes it after extraction, including error paths.
* Cache corruption, invalid signatures, changed permissions, cancellation and
  wrong environment fail closed. The production adapter has no local fallback.
* Existing read-only rootfs, fresh job-local workspace, bounded outputs,
  lease fencing and cleanup are unchanged. Legacy privileged test adapters
  retain their independent archive verification path.

## Deliberate limits

The complete TeX driver and its conservative bibliography/cross-reference
passes remain unchanged. Ordinary LaTeX macros may read and write auxiliary
files or change the output without a standard rerun warning; a single-pass
result must not silently be marked as a complete paper. Cross-job .aux/.bbl,
font and rootfs-tree caches are not enabled.

Next: obtain phase metrics with the previous timing instrumentation after
reviewed deployment; compare archive staging, extraction and TeX times with
representative projects. Prototype a separately labeled preview-only mode
and a full compile mode with different artifact identity; require actual
PDF/BibTeX/cross-reference regression tests before any optimization skips
passes. Explore sealed read-only base rootfs layers with job-local overlays
only if mount teardown, trust and disk quotas can be independently verified
on the production-equivalent Linux/gVisor environment. Do not reuse guest-
writable directories or auxiliary files between projects.
