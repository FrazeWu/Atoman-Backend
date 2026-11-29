# Papers fast preview and full compile

Full compilation remains the default for API calls and the explicit complete
compile action (also AI repair). Fast preview uses the same pinned engine,
isolation, timeout, quotas, no-shell-escape flags and immutable source bytes
but executes one TeX pass with no separate BibTeX or rerun loop. Lua retains
its nosocket restriction. A fast preview may contain missing citations,
references, contents or incomplete pagination and is not a submission PDF.

Compile mode is an immutable job field; automatic identities and queue reuse
are mode-specific. Existing jobs receive full through the additive GORM
migration. Fast snapshots are version 2 with an explicit fast mode; old
workers reject the unknown snapshot version. The launcher compares both
job and snapshot mode before staging. Complete snapshot v1 identity remains
unchanged. History excludes fast by default for old clients; updated clients
request include_preview=true and label the result. Shared PDF always selects
a full successful result. The owner preview PDF is served inline as
paper-preview.pdf; the UI disables its formal download and submission page
count, including while a full result is loading. This is a workflow guard,
not DRM: an authorized viewer can still save bytes used by their browser.

## Deployment gate (not enabled by this change)

1. Back up and run the repository's reviewed migration; confirm existing rows
   are full, invalid modes are rejected, and launcher/worker DB roles remain
   least-privileged.
2. Deploy compatible API, launcher/worker and the updated frontend with the
   new enable_fast_preview fields left false. Refresh clients.
3. Exercise real projects on a production-equivalent isolated Linux/gVisor
   environment: all three approved engines, multiple reference and BibTeX
   documents, CJK, image/figure and SyncTeX, failure/cancel and cleanup.
4. Enable enable_fast_preview=true in both protected launcher and API configs
   only after the reviewed acceptance. Keep the flag off for the older P0
   environment. Verify mode-specific task counts and actual elapsed time.
5. To disable, turn off API fast admission first; let in-flight fast jobs
   finish or cancel using normal controls. Never rename historical fast
   results to full. Before reverting to an old launcher/API, drain fast
   jobs; retain additive mode metadata.

The current tests use synthetic PDF bytes and stub compiler executables to
verify the mode and control-flow contracts; they do not measure TeX speed or
validate actual PDF layout/citation rendering on the production host. Do not
claim an observed wall-clock speedup from the number of passes alone.
