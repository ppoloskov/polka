# Handover

## Hardening, OIDC/Forward-Auth, Refactor & Performance — 2026-12-06

Completed full security hardening, OIDC (Dex/Authelia/etc.) + trusted-proxy forward-auth + revocable OPDS app passwords, structural backend/frontend refactor, and pure-Go performance optimizations on `main` (preserving all untracked user files).

- **Security**: Removed git-tracked `internal/server/secret.key` (ephemeral in-memory key when `dataDir == ""`); added `serveSafeImage` chokepoint closing stored XSS / CSP bypass on covers & reader binaries; added Go `http.CrossOriginProtection` CSRF middleware; made `--auth` fail-closed (`required`/`public`/`demo`) and fixed `README.md`; gated `X-Forwarded-*` & forward-auth on `POLKA_TRUSTED_PROXIES`; rate-limited HTTP Basic Auth with per-user epoch invalidation; confined `Library` & `syncer.MakeOffline` & web INPX path mode via `os.OpenRoot`/symlink confinement; added `http.MaxBytesReader`, decompression/JXL pixel/recursion caps, SMTP timeouts, and XML-encoded `/opds/opensearch`.
- **OIDC / Forward-Auth / OPDS App Passwords**: Added `internal/server/oidc.go` (`coreos/go-oidc/v3` + `oauth2` PKCE + encrypted state cookie + `/userinfo` fallback + group-to-admin sync), `internal/server/proxyauth.go`, and `internal/server/apppasswords.go` backed by `user_identities` and `app_passwords` in `users.db`, with LoginPage OIDC UI and KosyncDialog OPDS app-password management.
- **Performance (CGO_ENABLED=0)**: Shared `internal/db` (`OpenRO` CPU-sized `query_only` + `mmap` pool, `OpenBulk` unjournaled staging swap via `Store.ReplaceFromStaging`); schema v6 `books.authors_json` + `genre_counts`; indexed `CatalogShelves` sampling; rarest-genre `SimilarBooks`; `Library` LRU `archivePool` (`O(1)` 7z/ZIP lookups, 5.25 µs/op), `epubCache`, persistent JXL disk cover cache; `gzhttp` response compression; `PdfReader` canvas virtualization & cleanup.
- **Frontend**: Unified `apiFetch` + `@tanstack/react-query` + Tailwind CSS v4 plugin + keyed route mounts + `ErrorBoundary` + `safeStorage` + fixed 7 missing `booklist.*` i18n keys + automated static `i18n.test.js` completeness guard.

## Multiple-library delivery — 2026-10-22

Luna implementation is complete in the isolated managed checkout:
`/Users/paul/.codex/worktrees/multiple-libraries/polka`, branch
`codex/multiple-libraries-consolidation`, exact head `a6d31b6`.
This primary checkout's unrelated source changes and unsafe identity experiment
were preserved and are excluded from the feature PRs. Do not merge them into the
series. The isolated README/AGENTS/handover and work queue are authoritative.

Final PR: https://github.com/ppoloskov/polka/pull/12. Ordered stack:
#1 → #2 → #3 → #4 → #8 → #6 → #7 → #9 → #10 → #11 → #12.
#5 is closed/superseded. PRs are open and unmerged; no merge was authorized.

Exact final head passed full Go tests/vet/server+desktop builds, 57 web tests/build,
native baseline upgrade/restarts and both-source HTTP acceptance. Live IAB review
verified source selection, unavailable personal cards, manual update counts and
own-root reading. Docker/image swap and Windows runtime remain untested; Windows
importer cross-compile passed. GitHub CI reported no workflow/status checks.

Migration preserves existing configuration, mounts, IDs and personal state with
no startup scan or setup. Libraries update manually through staged atomic target
publication. Unknown legacy identities are never fuzzy-matched; explicit source
replacement retains uncertain old entries unavailable. Polka progress is per ID;
KOReader's digest-only bridge remains ambiguous for identical copies. Optional
OPDS filtering was deferred outside the checkout; no new CLI/dependency/framework.
Validation artifacts and a saved UI screenshot are under
`/private/tmp/polka-validation`. Temporary servers/tabs were stopped/closed.

## Upstream review — 2026-10-22

The current source was reviewed against live upstream main `01c2712`, an
ancestor of HEAD. The detailed findings, shared-file split, exclusion list,
compatibility decisions, and required checks are in `docs/upstream-pr-review.md`.
Proposed groups: dialog viewport, multiple FB2 series, browsing controls, and
safe catalog replacement. FB2 kosync is deferred; no branches or PRs were made.

The earlier identity-preservation claims below describe implementation intent,
not established safety. Current maximum-ID allocation can reuse historical IDs;
the actual identity functions collide for distinct titles; automatic matching
on legacy sources conflicts with AGENTS.md. Replacement submission is blocked
until those issues and failure/retry behavior are resolved. Source metadata alone
does not establish identity. Author grouping also crashes on inherited object
keys, language state can outlive its author route, and storage access is unguarded.

Focused Go/Node/SQLite probes confirmed identity collisions, grouping crashes,
the allocation hazard model, and series backfill SQL. Full Go suites did not
start because dependencies/caches were unavailable; Vitest is not installed and
web/dist is absent. No application build or browser acceptance was completed.
No dependencies or production code were changed. Temporary identity proof code
was written only under the OS temporary directory; it used extracted current
functions and the standard library. Review edits are documentation only.

## Current state

INPX replacement now snapshots unique normalized author/title identities from
the old catalog and counts identities in the incoming dump. The importer
reuses the old numeric book ID only when the identity is unique in both
catalogs; unmatched incoming books are allocated above the previous maximum
ID. This keeps lists, ratings, and reading progress attached where a unique
match exists and prevents unmatched old IDs from displaying another book.

Successful imports record the source basename in `meta.inpx_filename` and a
SHA-256 of the exact INPX bytes in `meta.inpx_sha256`. If a saved basename is
known and differs from the next source, replacement allocates a separate ID
range without carrying author/title matches across catalogs. Legacy installs
with no saved basename retain best-effort matching on their first replacement;
the importer writes the new identity only after a successful catalog load.

Cover cache state is cleared after catalog clear, and cover URLs include a
hash of the book title and authors so a browser fetches a new image when an ID
is reused for another book without putting the title in the URL. Cover HTTP
responses use private revalidation.

Book list payloads now include author IDs and language alongside display data.
Book cards use author IDs to link to `/author/:id`; author pages offer a
series-grouping toggle and language filter. Bulk download IDs are taken from
the filtered set. Grid/list preference is saved in browser local storage.

## Important gotchas

- The users database stores book references as numeric IDs and is independent
  of the catalog database. A catalog replacement must preserve IDs or explicitly
  remap user references.
- Matching uses normalized title plus the sorted normalized author names.
  Ambiguous identities in either catalog are excluded. No-author books are not
  matched. The incoming catalog is scanned once before import for this check.
- `collection_name` comes from INPX `collection.info`; it is distinct from the
  local `.inpx` filename. Web uploads must pass the original upload filename,
  since the server copies them to a temporary path.
- New IDs are reserved above the old maximum to prevent collisions with IDs
  intentionally reused later in the import stream.
- `Library.Cover` caches both successful and missing results by numeric ID.
  Reset this cache whenever catalog contents are replaced.
- The `bookIdentityColumns` and `bookMetadataColumns` constants define the
  positional scan contract for every book-list query. Keep `scanBooks` in sync
  when adding author IDs or language to the book payload. `BookDetails` also
  selects `bookColumns`; update its `QueryRow.Scan` in the same change or the
  book detail API fails with a column-count scan error.
- Cover 404s are a separate path from the book detail API: `BookFile` must
  resolve the catalog ID, then `Library.Cover` must find an embedded or
  sidecar cover under the configured library root. Missing rows, archives,
  files, or covers all surface as 404; inspect those separately from a detail
  endpoint 500 after changing catalog dumps.
- Existing untracked files were present before this work; preserve them.

## Checks and known errors

- Go files were formatted with `gofmt`.
- `git diff --check` passed.
- Automated tests were not run.
- The previous build attempt could not complete: Go modules were unavailable
  offline and `web/dist` was absent. Re-run a build when dependencies and the
  frontend build output are available.
- A formatting attempt initially exposed a misplaced brace in the server import
  edit; it was corrected before continuing.

## Reader/OPDS image review — 2026-10-27

- Observed: AU has one labeled Polka deployment, media/polka; its pod is Ready,
  has zero restarts, and actually runs
  `registry.au.poloskov.net/ppoloskov/polka@sha256:849ed2bc7c69a2bc7822a36ada5b6b8903bd71a09afb7ec2850e506658683842`.
  `/Users/paul/kube/apps/media/polka.cue` pins that same digest. The isolated
  checkout's publication evidence maps it to reader commit `3268cf4`.
- That commit's ReembedBinaries embeds original sidecar JPEG XL bytes in FB2
  downloads, and jxlToJPEG lacks alpha compositing. Later commits `d50730a`
  (download normalization) and `4674b6c` (white compositing) fix those paths.
- Registry HEAD verified that tag `multiple-libraries-browsing-dddd0c9`
  resolves to `sha256:8b505d2c430d8e6b38c6babe67b16d8916709b08fbe6332c698973add3b21f2d`.
  Isolated handover records this as containing both fixes plus reader i18n.
  Publishing did not update the pinned deployment.
- Remaining gaps in newer code: normalizeCover silently returns original JXL
  when decoding fails; Binary only normalizes sidecar fallback, and CompleteFB2
  only processes missing binaries, leaving existing embedded JXL unchanged.
  Reader image responses also permit 86400 seconds of caching.
- Focused validation passed in the isolated checkout with `-tags=nodynamic`:
  TestJXLAlphaCompositesOntoWhite, TestSidecarJXLNormalizes, and the existing
  temporary overlay probes TestReviewTransparentJXL/TestReviewDownloadJXL.
  The latter confirmed transparent JXL becomes white JPEG and downloaded FB2
  embeds JPEG rather than JXL. Initial testing was blocked by cache permissions;
  rerunning with approved cache access passed. These are local path checks,
  not authenticated production acceptance or a full application test suite.
- No application code or cluster resources changed. No authenticated live book
  was exercised; individual failing books remain unverified. Keep this primary
  checkout's unrelated changes separate from the isolated feature branch.
