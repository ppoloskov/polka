# Polka 

**Your home e-book library — fast, private, and beautiful.**

Polka (Russian for *"bookshelf"*) is a self-hosted library for e-book
collection. Point it at a folder of books — or import a huge `.inpx` catalog —
and get a polished web interface with search, covers, annotations, an online
reader, reading lists, ratings, recommendations, and an OPDS feed for every
mobile reading app.


![Polka home page — personal shelves with covers, search, and reading progress](docs/screenshot-home.png)

---

## Highlights

- **Built for big collections.** A 690,000-book catalog imports in about a
  minute and stays instant to browse and search (SQLite + FTS5 under the hood).
- **Read in your browser.** A clean, newspaper-style reader for FB2, EPUB and
  TXT with continuous scrolling, themes (light / sepia / dark), adjustable
  fonts, footnotes, live tables of contents, and per-user reading progress.
  PDF opens in a dedicated reader with the same progress tracking.
- **Find your next book.** Personal shelves: *Reading now*, *Want to read*,
  *Continue the series*, and *For you* — recommendations scored from your
  ratings, lists, and reading history. Plus "similar books" on every book page,
  optionally enriched by external sources (FantLab, TasteDive).
- **Search everything.** Titles, authors, series, genres — and ISBN: paste an
  ISBN in any format and Polka finds the book locally or resolves it via
  Open Library / Google Books.
- **Browse books your way.** Book lists can switch between cover grids and
  compact lists. Author pages link from book cards and can group by series,
  filter by language, and download the filtered books as one ZIP.
  Fork contribution readiness and known limitations are tracked in the
  [upstream PR review](docs/upstream-pr-review.md).
- **Reading lists & ratings.** Build custom lists, mark books you want to read,
  rate books 1–5 — average ratings are visible to everyone on your server.
  External ratings (LiveLib, Google Books, Open Library) can be enabled per
  source by the admin.
- **Curated collections.** Well-known book lists — *100 Books of the Century*
  (Le Monde), BBC's *The Big Read*, the Norwegian Book Club's *100 best books*
  and more — ship with Polka and appear as home-page shelves showing which of
  the listed books you already have. Add your own as a JSON list of
  "author + title", or enable an external source (Forbes.ru book selections,
  polled daily; off by default). See [`collections/`](collections/README.md).
- **OPDS catalog.** Connect Moon+ Reader, KOReader, FBReader, or any other
  OPDS-capable app: new books, browse by author, series and genre, your
  "reading now" shelf, and search.
- **E-ink reader progress sync.** Polka speaks the KOReader sync protocol
  (kosync): KOReader on PocketBook, Kindle, Kobo, reMarkable and friends
  pushes the reading position straight to your server, and books read on
  the device show their progress on Polka's "Reading now" shelf. Each user
  sets a device password in the top-bar "E-reader" dialog.
- **Send to your e-reader.** Configure SMTP once and e-mail any book straight
  to your Kindle / Kobo / PocketBook from its page (the SMTP password is stored
  encrypted).
- **Multi-user.** Accounts with admin/reader roles, per-user progress, lists
  and ratings. Or run it fully open on a trusted home network.
- **Add books from the browser.** Upload fb2 / epub / pdf / djvu / txt / mobi;
  metadata is extracted automatically and three-level duplicate detection
  (file hash → text hash → fuzzy metadata) keeps your collection clean.
- **Two languages.** English and Russian UI, switchable in one click; genre
  names and the OPDS feed are localized too.
- **Mobile-friendly + PWA.** Add Polka to your phone's home screen and it
  behaves like an app.
- **Desktop apps that don't need a server.** Native-feel clients for Windows
  and Linux work fully standalone: your library, reader, lists and ratings
  live right on your machine — no server, no account, no internet required.
  Optionally connect them to your Polka server later and get two-way sync of
  progress, ratings, and lists, including offline copies of selected books.

## Quick start

### Docker (recommended for servers)

```sh
docker run -d --name polka \
  -p 12791:12791 \
  -v polka-data:/data \
  -v /path/to/your/books:/books \
  ghcr.io/vestigiumincaligne/polka:latest
```

Open `http://localhost:12791`, sign in with the bootstrap admin account
(created on first run — see the container log: `docker logs polka`), and start
exploring. Or use [docker-compose.yml](docker-compose.yml):

```sh
docker compose up -d
```

### Desktop app — no server required

If you just want a personal library on one computer, skip the server entirely:
install the desktop app from the [releases](../../releases) page
(`polka-setup-<version>.exe` on Windows, `.deb`/`.rpm` on Linux) and launch
**Polka**. It opens in its own window, stores everything locally, and works
offline. You can connect it to a server later at any time — nothing to
reconfigure.

### Prebuilt binaries and installers

Grab the latest [release](../../releases):

| Platform | What you get |
|----------|--------------|
| Windows  | `polka-setup-<version>.exe` — installer for the desktop app (server included) |
| Linux    | `.deb` / `.rpm` packages (amd64, arm64), plus standalone binaries |
| Raspberry Pi | 64-bit OS → `polka-linux-arm64` (or the arm64 `.deb` / Docker); 32-bit OS → `polka-linux-arm` |
| Any      | `polka` server binary — single file, no dependencies |

Run the server directly:

```sh
polka serve --library-dir /path/to/books
```

### Build from source

Requires Go 1.26+ and Node 20+.

```sh
git clone https://github.com/vestigiumincaligne/polka
cd polka
make build        # builds web UI + bin/polka + bin/polka-desktop
./bin/polka serve --library-dir /path/to/books
```

## Importing a large catalog

Persistent INPX/folder libraries have been implemented as an unmerged
[validated PR series ending at #12](https://github.com/ppoloskov/polka/pull/12).
Implementation and current compatibility documents are in the isolated managed
checkout at `/Users/paul/.codex/worktrees/multiple-libraries/polka`.
This checkout preserves its unrelated work and earlier replacement experiment;
see [handover.md](handover.md) for delivery order and validation boundaries.

Polka understands `.inpx` index files (MyHomeLib / Flibusta format) — both
from the command line and from the web UI (*Manage → Import*):

```sh
polka import --inpx collection.inpx --data-dir /path/to/data --library-dir /path/to/archives
```

You can also import an inpx that already sits on the server (e.g. a
mounted or NFS collection) straight from the web UI — paste its path in
*Manage → Import* instead of uploading. The book archives are looked up
under `--library-dir`.

Book files may sit in plain folders or inside **ZIP or 7z archives** (the
usual Flibusta layout, e.g. `f.fb2-…​.7z`) — Polka reads them directly, no
unpacking needed.

Hundreds of thousands of records import in about a minute. Re-importing
replaces the catalog but **never touches user data** — accounts, progress,
ratings and lists live in a separate database and survive re-imports.

During replacement, Polka keeps book IDs for author/title matches that are
unique in both catalogs. This preserves user-data references even when INPX
IDs change. Books without a unique match receive IDs above the old
catalog range, so stale list entries cannot silently point at an unrelated
book. Polka records the imported INPX basename and SHA-256 fingerprint. A
replacement with a different known basename starts a separate ID range;
cross-catalog list and progress matching is a separate operation. Existing
installations without a recorded basename keep the current best-effort ID
matching for their first replacement. Covers are reloaded after replacement.

## The desktop apps

`polka-desktop` opens Polka in its own window (WebView2 on Windows, Chromium
app window on Linux) and can work two ways:

- **Standalone (default)** — a personal library on your computer. No server,
  no sign-in, works completely offline.
- **Connected** — point it at your Polka server (*Server* page in the app):
  the full catalog is available online, selected books are downloaded for
  offline reading, and progress / ratings / lists sync both ways automatically.

## OPDS

Point your reading app at `http://your-server:12791/opds` — no converting or
copying files, the books open straight on the device. Authentication is HTTP
Basic with your Polka account. The catalog has new books, **browse by author,
by series, and by genre** (alphabetical), search, and a personal "Reading now"
feed; downloads work in fb2, zip, epub, and pdf. The admin can turn OPDS on or
off and copy the connection address in *Manage → OPDS*.

## E-ink readers (PocketBook, Kindle, Kobo…)

Install [KOReader](https://koreader.rocks) on the device, then:

1. **Books**: add the OPDS catalog `http://your-server:12791/opds`
   (your Polka login and password) — browse, search and download right
   on the device. PocketBook owners can also use Polka's *Send to
   e-reader* button with their `@pbsync.com` address.
2. **Progress sync**: in Polka's top bar open *E-reader*, set a device
   password; on the device: *Tools → Progress sync*, server address =
   your Polka URL, username = your Polka login, password = the device
   password. KOReader devices can share positions for matching files. For
   **FB2**, Polka also translates positions to and from the web reader;
   other formats currently update the shelf percentage only. See
   [FB2 progress sync](docs/fb2-progress-sync.md) for behavior and limits.

## Configuration

Everything has a sensible default. The most useful flags of `polka serve`:

| Flag | Default | Meaning |
|------|---------|---------|
| `--addr` | `:12791` | listen address |
| `--data-dir` | `~/.polka` | database, settings, covers cache |
| `--library-dir` | — | folder with books (or inpx archives) |
| `--auth` | `required` | `required` (accounts), `public` (open access), or `demo` (ephemeral guests) |
| `--trusted-proxies` | — | comma-separated reverse-proxy CIDRs/IPs trusted for `X-Forwarded-*` and forward-auth (`POLKA_TRUSTED_PROXIES`) |

### OIDC & Reverse-Proxy SSO (Dex, Authelia, Authentik, Keycloak, Pocket ID)

Polka supports standard **OpenID Connect (Authorization Code + PKCE)** via environment variables or CLI flags.

Register a confidential (or public PKCE) client in your identity provider with redirect URI:

```text
https://polka.example.com/auth/oidc/callback
```

Then configure Polka:

```sh
POLKA_AUTH=required
POLKA_OIDC_ISSUER=https://auth.example.com
POLKA_OIDC_CLIENT_ID=polka
POLKA_OIDC_CLIENT_SECRET=your-secret          # optional for public PKCE clients
POLKA_OIDC_PUBLIC_URL=https://polka.example.com
POLKA_OIDC_DISPLAY_NAME=Authelia              # button label: "Sign in with Authelia"
POLKA_OIDC_ADMIN_GROUPS=polka-admins
# Optional: hide/disable browser password login (OPDS app passwords & kosync stay active)
POLKA_OIDC_DISABLE_LOCAL_LOGIN=true
```

All OIDC environment variables (each also has a matching `--oidc-*` CLI flag):

| Variable | Default | Meaning |
|----------|---------|---------|
| `POLKA_OIDC_ISSUER` | — | OIDC issuer URL (with `/.well-known/openid-configuration`) |
| `POLKA_OIDC_CLIENT_ID` | — | OAuth2 / OIDC client ID (required when issuer is set) |
| `POLKA_OIDC_CLIENT_SECRET` | — | Client secret (optional for public PKCE clients) |
| `POLKA_OIDC_PUBLIC_URL` | auto | Public base URL for callbacks (recommended behind a reverse proxy) |
| `POLKA_OIDC_DISPLAY_NAME` | `SSO` | Login button label |
| `POLKA_OIDC_SCOPES` | `openid,profile,email,groups` | Comma-separated OIDC scopes |
| `POLKA_OIDC_GROUPS_CLAIM` | `groups` | Token / `/userinfo` claim containing group names |
| `POLKA_OIDC_ADMIN_GROUPS` | — | Comma-separated group names granted Polka `admin` role |
| `POLKA_OIDC_DISABLE_LOCAL_LOGIN` | `false` | Disable local password login (also skips creating bootstrap `admin` when admin groups are set) |
| `POLKA_OIDC_AUTO_LINK_LOGIN` | `false` | Automatically link external login to an existing local account with the same username |
| `POLKA_OIDC_END_SESSION_URL` | auto | Override IdP logout redirect URL |
| `POLKA_TRUSTED_PROXIES` | — | Comma-separated reverse-proxy IPs/CIDRs trusted for `X-Forwarded-*` headers |

For **reverse-proxy forward-auth** (e.g. Authelia / Authentik / Traefik injecting `Remote-User` headers), `POLKA_TRUSTED_PROXIES` is mandatory:

```sh
POLKA_AUTH=required
POLKA_TRUSTED_PROXIES=127.0.0.1/32,172.16.0.0/12
POLKA_PROXY_AUTH=true
POLKA_PROXY_AUTH_ADMIN_GROUPS=polka-admins
# Optional header / behavior overrides:
# POLKA_PROXY_AUTH_USER_HEADER=Remote-User
# POLKA_PROXY_AUTH_NAME_HEADER=Remote-Name
# POLKA_PROXY_AUTH_EMAIL_HEADER=Remote-Email
# POLKA_PROXY_AUTH_GROUPS_HEADER=Remote-Groups
# POLKA_PROXY_AUTH_AUTO_LINK_LOGIN=false
# POLKA_PROXY_AUTH_LOGOUT_URL=https://auth.example.com/logout
```

**OPDS & KOReader with SSO:** Because OPDS clients use HTTP Basic Auth, OIDC and forward-auth users can create revocable **OPDS App Passwords** in the top-bar *E-reader* dialog and use their Polka login + app password in KOReader, Moon+ Reader, or FBReader.

External rating/recommendation sources are configured in the web UI
(*Manage → External ratings / Similar books*) and are **off by default**
except local recommendations — nothing is queried without the admin's
consent.

## Tech notes

- Single Go binary; the React frontend is embedded at build time.
- SQLite (pure-Go driver) with WAL and FTS5 — no database server to run.
- User data (accounts, sessions, progress, ratings, lists) is stored
  separately from the catalog and survives re-imports; so do curated
  collections, which are re-matched against the catalog after every import.
- Sync between desktop clients and the server is state-based with
  last-write-wins per record.

## Support the project ❤️

Polka is free and MIT-licensed. If it made your library nicer, you can support
development through the **Sponsor** button on this repository — it genuinely
helps.

Bug reports and feature ideas are welcome in [Issues](../../issues).

## License

[MIT](LICENSE)

## Image troubleshooting

For reader and OPDS image issues, see the 2026-10-27 review in
`handover.md`. The AU deployment still pins an image older than the JPEG XL
download and alpha-compositing fixes in the isolated feature checkout.
