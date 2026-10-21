# Handover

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
  when adding author IDs or language to the book payload.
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
