# Polka agent context

## North star

Polka is a private, reliable e-book library. Preserve user data and make book
identity dependable across catalog imports while keeping the catalog fast to
rebuild and browse.

## Important boundaries

- `internal/store` owns the catalog schema and query behavior.
- `internal/auth` owns accounts and per-user state in the separate users DB.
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
- Author pages use `/author/:authorId`; author links need IDs from the catalog,
  and filtered bulk downloads must be generated from the visible book set.
- Preserve unrelated working-tree files and changes.
- Keep `README.md`, this file, and `handover.md` current as repository context.

## Working conventions

- Keep changes narrow and explain compatibility implications.
- Run only the checks requested by the user or required by task instructions.
- Avoid editing generated or user-owned artifacts unless explicitly asked.
