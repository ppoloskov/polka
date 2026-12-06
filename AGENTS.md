# Polka agent context

## North star

Polka is a private, reliable e-book library. Preserve user data and make book
identity dependable across catalog imports while keeping the catalog fast to
rebuild and browse.

## Important boundaries

- `internal/db` owns shared SQLite connection profiles (`OpenRW`, `OpenRO`, `OpenBulk`), safe URI-escaped DSNs, and `WithTx`/`QueryAll`.
- `internal/store` owns the catalog schema (v7: persistent `libraries` + monotonic `book_id_high_water` from v6, denormalized `books.authors_json` and materialized `genre_counts` in v7) and query behavior (`readDB` query-only pool + `ReplaceFromStaging` atomic unjournaled swap).
- `internal/auth` owns accounts, sessions, `user_identities` (OIDC/proxy), `app_passwords` (OPDS Basic Auth), and per-user state in `users.db`.
- `internal/server/media.go` (`serveSafeImage`) is the single chokepoint for serving covers and reader images (MIME sniffing, raster allowlist, JXL pixel cap + white alpha, `ETag`, `Cache-Control: private`). Never serve raw untrusted book MIME types inline.
- `POLKA_AUTH` is fail-closed (`required`, `public`, `demo` only); `X-Forwarded-*` and `POLKA_PROXY_AUTH` headers are strictly gated by `POLKA_TRUSTED_PROXIES`.
- INPX catalog replacement is performed by `internal/server/manage.go` and
  `internal/importer`; it must not silently reassign an old user reference to
  an unrelated book.
- `meta.inpx_filename` and `meta.inpx_sha256` record the last successfully
  imported source. Legacy databases without these keys are identity-unknown;
  do not infer or migrate their user references automatically.
- Covers are cached in `internal/library` by catalog book ID. Clear that cache
  when replacing a catalog, and ensure HTTP caches revalidate mutable cover URLs.
- Book-list JSON is built by `bookJSON` in `internal/server/api.go` from
  `internal/store.Book`; keep author IDs and language fields aligned with the
  query columns in `internal/store/queries.go` when changing list behavior.
  `BookDetails` uses the same positional `bookColumns` fragment and its scan
  must stay aligned too; a mismatch breaks `/main/getBooks/getBookForm`.
- Author pages use `/author/:authorId`; author links need IDs from the catalog,
  and filtered bulk downloads must be generated from the visible book set.
- Preserve unrelated working-tree files and changes.
- Keep `README.md`, this file, and `handover.md` current as repository context.

## Working conventions

- Persistent multiple libraries are planned in
  `docs/specs/requests/multiple-libraries.md`, not implemented. Confirmed scope:
  separate entries/state per library and manual updates only. Preserve existing
  public book IDs; plan source-scoped identities, retained missing entries,
  atomic updates, and conservative legacy attachment. INPX identity guarantees,
  unknown historical IDs, and file-revision/client guards remain review blockers.
- Multiple-library release compatibility is mandatory: replacing only the image
  must preserve existing deployment configuration, mounts, IDs, user state,
  clients, uploads and legacy import entrypoints. Migration is automatic; source
  verification/onboarding must never gate continued existing use. Preserve legacy
  flag/env root resolution until explicitly adopted into saved configuration.
- Implementation is authorized as a slim validated PR series using Luna agents
  in `/Users/paul/.codex/worktrees/multiple-libraries/polka`, based on fork main
  `52a2e29`. Preserve this dirty checkout. The isolated checkout owns the current
  compatibility contract, work queue, implementation status and PR delivery.

- Keep changes narrow and explain compatibility implications.
- Run only the checks requested by the user or required by task instructions.
- Avoid editing generated or user-owned artifacts unless explicitly asked.

## Upstream contribution review

- See `docs/upstream-pr-review.md` for the 2026-10-22 review against upstream
  `01c2712`. Keep FB2 kosync protocol/reader changes out of proposed PRs; the
  independent e-reader dialog viewport fix remains eligible.
- Catalog replacement is not ready for submission: historical ID allocation,
  fuzzy identity collisions, and the legacy identity-unknown contract need fixes.
- Assemble PRs by behavior and shared-file hunks, including uncommitted work;
  preserve local archives, diagnostic scripts, and patch exports.

## Multiple-library delivery

The completed feature is isolated at
`/Users/paul/.codex/worktrees/multiple-libraries/polka`, head `a6d31b6`,
with the validated unmerged PR stack ending at
https://github.com/ppoloskov/polka/pull/12. This primary checkout retains unrelated
user changes and the earlier identity experiment; do not stage or publish them
with the feature. Use the isolated context documents for current feature truth.

Image review (2026-10-27): live AU media/polka and kube CUE both pin
`sha256:849ed2bc7c69a2bc7822a36ada5b6b8903bd71a09afb7ec2850e506658683842`,
predating JPEG XL download normalization and alpha compositing. See handover.md
for verified replacement digest, focused checks, and remaining conversion gaps.
This review did not change code or deploy anything.
