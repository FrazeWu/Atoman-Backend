# Fandol CJK compatibility candidate

This is a separate, font-only candidate derived from the verified 2026-11-25 CJK image. The older CJK environment and trust configuration remain valid and unchanged. No second TeX Live or unverified font download is installed.

* Source: Debian trixie authenticated package index, texlive-lang-chinese version 2024.20250309-1.
* Package SHA-256: 583cd26483b79d32191a8d0a198e80546415d6eca4f23a4bedd253ebdb661291.
* Image configuration ID: sha256:894f030944fd8c93fa410445960a57ba0325485a62d3902b3ea72ef52a9a0873.
* Normalized archive SHA-256: 1cc115af192186ec58c2792e7a96ab501e6d53fe23b7923f2d1fd2cd35e38aef.
* Normalized archive: 1,637,450,240 bytes, 44,825 entries, 86 normalized absolute symlinks, no stripped privilege bits.
* Only the eight Fandol OTF files and their license documentation are copied. Fandol is licensed under GPL with the font exception. Preserve the upstream notices and comply with the source obligations if distributing the image.

Build with scripts/papers/academic-cjk/build-fandol-candidate.sh, using a private directory containing the hash-verified Debian package. Normalize the Docker export with the existing operator-local normalizer. A different image or archive must be reviewed and pinned separately.

Acceptance on 2026-11-30:
- Read-only, nonroot, network-disabled Docker smoke: default ctexart and ctexbook; three XeLaTeX passes, BibTeX, SyncTeX and no missing-character warnings.
- TestAcademicXeLaTeXLive with PAPERS_ACADEMIC_CJK_FANDOL_TEST=1 and PAPERS_ACADEMIC_CJK_TEST_ARCHIVE set to the exact local archive: real gVisor compilation completed, 28,796-byte PDF, resource limits and cleanup verified, nonempty SyncTeX and no missing-character warnings.

Production selection still requires a separate signed release, verified publication, matching API and launcher configuration, an empty compile queue, and the existing explicit operator opt-ins. Keep the previous archive and release available for rollback. Do not activate an unsigned environment or change sandbox policy.
