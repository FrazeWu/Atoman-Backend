# OracleGraph / 甲骨文 native module

- Canonical frontend route: `/oracle` (catalog, practice, research, profile, entry).
- Public API namespace: `/api/v1/oracle`. All JSON success responses use the shared data envelope.
- GET /stats, /entries (q, origin, status, sort, stage, page, limit), /entry (id), /samples (id,page,limit), /inscription (id,n), /quiz (stage,count), /research.
- GET /image and /context: id, n, kind (preview/rubbing/facsimile), size (thumb/medium/large). Indexed archive members only, bounded archive sizes, pixels and concurrent decoding. /context returns a resized whole plate for OBIMD. No unrestricted file endpoint.
- GET /profile and PUT /profile require the regular AToMAN session, and are private/no-store. PUT body is {revision,payload}, with validated v1/v2 backup shape. First revision 0, stale revisions 409. No user ID accepted from the client. User payloads are research drafts, not source corpus edits.
- Corpus import: build cmd/import_oracle; run without -apply to validate source. Explicit -apply uses configured PostgreSQL and refuses nonempty catalog, copies within one transaction and verifies counts. Run the migration before traffic cutover. Only new oracle_* tables are added. The source SQLite files remain read-only and are not needed by runtime Go API.
- Original archives remain at ATOMAN_ORACLE_ARCHIVE_ROOT (default /opt/oraclegraph/raw). Validate service account read permissions and archive availability before switching.
- 37,976 entries, 260,391 samples, 10,077 documents, 21,941 sentences, 115,319 tokens, 500 curriculum entries, 30 candidates, 64 source-grounded comparison pairs. No new verified decipherment.
- Test full import using ORACLE_TEST_CORPUS=/opt/oraclegraph/OracleGraph go test ./cmd/import_oracle -run TestFullCorpusImport -v (isolated PostgreSQL schema). Keep old site active until production native UI and migration exports pass.
