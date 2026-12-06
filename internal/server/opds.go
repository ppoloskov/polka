package server

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vestigiumincaligne/polka/internal/auth"
	"github.com/vestigiumincaligne/polka/internal/genres"
	"github.com/vestigiumincaligne/polka/internal/library"
	"github.com/vestigiumincaligne/polka/internal/store"
	"golang.org/x/sync/errgroup"
)

// OPDS 1.2 (Atom) — catalog for mobile readers: Moon+ Reader,
// KOReader, FBReader, etc. Authentication is HTTP Basic.

const (
	opdsPageSize   = 40
	opdsNavType    = "application/atom+xml;profile=opds-catalog;kind=navigation"
	opdsAcqType    = "application/atom+xml;profile=opds-catalog;kind=acquisition"
	opdsSearchType = "application/opensearchdescription+xml"
	relAcquisition = "http://opds-spec.org/acquisition"
	relImage       = "http://opds-spec.org/image"
	relThumbnail   = "http://opds-spec.org/image/thumbnail"
)

type opdsFeed struct {
	XMLName xml.Name    `xml:"feed"`
	Xmlns   string      `xml:"xmlns,attr"`
	XmlnsDC string      `xml:"xmlns:dc,attr,omitempty"`
	XmlnsOP string      `xml:"xmlns:opds,attr,omitempty"`
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Links   []opdsLink  `xml:"link"`
	Entries []opdsEntry `xml:"entry"`
}

type opdsLink struct {
	Rel    string `xml:"rel,attr,omitempty"`
	Href   string `xml:"href,attr"`
	Type   string `xml:"type,attr,omitempty"`
	Title  string `xml:"title,attr,omitempty"`
	Length int64  `xml:"length,attr,omitempty"`
}

type opdsAuthor struct {
	Name string `xml:"name"`
}

type opdsCategory struct {
	Term  string `xml:"term,attr"`
	Label string `xml:"label,attr,omitempty"`
}

type opdsContent struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

type opdsEntry struct {
	Title      string         `xml:"title"`
	ID         string         `xml:"id"`
	Updated    string         `xml:"updated"`
	Authors    []opdsAuthor   `xml:"author"`
	Language   string         `xml:"dc:language,omitempty"`
	Issued     string         `xml:"dc:issued,omitempty"`
	Publisher  string         `xml:"dc:publisher,omitempty"`
	Identifier string         `xml:"dc:identifier,omitempty"`
	Categories []opdsCategory `xml:"category,omitempty"`
	Summary    *opdsContent   `xml:"summary,omitempty"`
	Content    *opdsContent   `xml:"content,omitempty"`
	Links      []opdsLink     `xml:"link"`
}

// opdsAuth — Basic authentication with a browser fallback to cookies.
// opdsEnabled — the admin can switch the OPDS catalog off.
func (s *Server) opdsEnabled(r *http.Request) bool {
	return s.users.GetSetting(r.Context(), "opds.enabled", "1") == "1"
}

func (s *Server) opdsAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.opdsEnabled(r) {
			http.NotFound(w, r)
			return
		}
		if s.authRequired() && s.currentUser(r) == nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="Polka", charset="UTF-8"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (s *Server) writeFeed(w http.ResponseWriter, feed *opdsFeed) {
	feed.Xmlns = "http://www.w3.org/2005/Atom"
	feed.XmlnsDC = "http://purl.org/dc/terms/"
	feed.XmlnsOP = "http://opds-spec.org/2010/catalog"
	feed.Updated = time.Now().UTC().Format(time.RFC3339)
	feed.Links = append(feed.Links,
		opdsLink{Rel: "start", Href: "/opds", Type: opdsNavType},
		// Two ways to search: an OpenSearch description and a direct
		// templated link — different clients understand different ones.
		opdsLink{Rel: "search", Href: "/opds/opensearch", Type: opdsSearchType},
		opdsLink{Rel: "search", Href: "/opds/search?q={searchTerms}", Type: opdsAcqType},
	)
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Write([]byte(xml.Header))
	if err := xml.NewEncoder(w).Encode(feed); err != nil {
		s.log.Warn("opds encode", "error", err)
	}
}

// opdsHumanSize formats a file size as KB/MB for the description line.
func opdsHumanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// stripAnnotationHTML converts simple annotation HTML (<p>, <br>, <em>...) to clean plain text.
func stripAnnotationHTML(s string) string {
	if s == "" {
		return ""
	}
	repl := strings.NewReplacer("</p>", "\n\n", "</P>", "\n\n", "<br>", "\n", "<br/>", "\n", "<br />", "\n", "<BR>", "\n")
	s = repl.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	inTag := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteByte(s[i])
			}
		}
	}
	lines := strings.Split(html.UnescapeString(b.String()), "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			if len(out) > 0 && !blank {
				out = append(out, "")
				blank = true
			}
			continue
		}
		out = append(out, t)
		blank = false
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func opdsBookEntry(b store.Book, meta *library.FB2Meta, genreCodes []string, lang string) opdsEntry {
	now := time.Now().UTC().Format(time.RFC3339)
	entry := opdsEntry{
		Title:   b.Title,
		ID:      fmt.Sprintf("urn:polka:book:%d", b.ID),
		Updated: now,
	}
	for _, name := range strings.Split(b.AuthorNames, ", ") {
		if name != "" {
			entry.Authors = append(entry.Authors, opdsAuthor{Name: name})
		}
	}
	if b.Lang != "" {
		entry.Language = b.Lang
	} else if meta != nil && meta.Lang != "" {
		entry.Language = meta.Lang
	}
	if b.Year > 0 {
		entry.Issued = strconv.Itoa(b.Year)
	} else if meta != nil && meta.Year != "" {
		entry.Issued = meta.Year
	}
	if meta != nil {
		if meta.Publisher != "" {
			entry.Publisher = meta.Publisher
		}
		if meta.ISBN != "" {
			entry.Identifier = "urn:isbn:" + meta.ISBN
		}
	}
	for _, code := range genreCodes {
		entry.Categories = append(entry.Categories, opdsCategory{
			Term:  code,
			Label: genres.NameLang(code, lang),
		})
	}

	var desc []string
	if b.SeriesTitle != "" {
		if b.SeqNumber > 0 {
			desc = append(desc, fmt.Sprintf("%s, №%d", b.SeriesTitle, b.SeqNumber))
		} else {
			desc = append(desc, b.SeriesTitle)
		}
	}
	if b.Year > 0 {
		desc = append(desc, strconv.Itoa(b.Year))
	}
	if b.Ext != "" {
		desc = append(desc, strings.ToUpper(b.Ext))
	}
	if b.Size > 0 {
		desc = append(desc, opdsHumanSize(b.Size))
	}
	metaLine := strings.Join(desc, " · ")

	var annotHTML, annotText string
	if meta != nil && meta.AnnotationHTML != "" {
		annotHTML = meta.AnnotationHTML
		annotText = stripAnnotationHTML(annotHTML)
	}
	switch {
	case annotText != "" && metaLine != "":
		entry.Summary = &opdsContent{Type: "text", Text: metaLine + "\n\n" + annotText}
		entry.Content = &opdsContent{Type: "html", Text: "<p>" + html.EscapeString(metaLine) + "</p>" + annotHTML}
	case annotText != "":
		entry.Summary = &opdsContent{Type: "text", Text: annotText}
		entry.Content = &opdsContent{Type: "html", Text: annotHTML}
	case metaLine != "":
		// Duplicate into summary and content: clients show different ones.
		entry.Summary = &opdsContent{Type: "text", Text: metaLine}
		entry.Content = &opdsContent{Type: "text", Text: metaLine}
	}

	id := strconv.FormatInt(b.ID, 10)
	switch strings.ToLower(b.Ext) {
	case "fb2":
		entry.Links = append(entry.Links,
			opdsLink{Rel: relAcquisition, Href: "/Images/zip/" + id, Type: "application/fb2+zip"},
			opdsLink{Rel: relAcquisition, Href: "/Images/fb2/" + id, Type: "application/x-fictionbook+xml", Length: b.Size},
		)
	case "epub":
		entry.Links = append(entry.Links,
			opdsLink{Rel: relAcquisition, Href: "/Images/fb2/" + id, Type: "application/epub+zip", Length: b.Size})
	case "pdf":
		entry.Links = append(entry.Links,
			opdsLink{Rel: relAcquisition, Href: "/Images/fb2/" + id, Type: "application/pdf", Length: b.Size})
	default:
		entry.Links = append(entry.Links,
			opdsLink{Rel: relAcquisition, Href: "/Images/fb2/" + id, Type: "application/octet-stream", Length: b.Size})
	}
	entry.Links = append(entry.Links,
		opdsLink{Rel: relImage, Href: "/Images/covers/" + id, Type: "image/jpeg"},
		opdsLink{Rel: relThumbnail, Href: "/Images/covers/" + id, Type: "image/jpeg"},
	)
	return entry
}

// loadOpdsBookMeta batch-loads cached file metadata and genres for an OPDS page.
func (s *Server) loadOpdsBookMeta(ctx context.Context, books []store.Book) (map[int64]*library.FB2Meta, map[int64][]string) {
	if len(books) == 0 {
		return nil, nil
	}
	ids := make([]int64, len(books))
	for i, b := range books {
		ids[i] = b.ID
	}
	genresByID, _ := s.st.BookGenresByIDs(ctx, ids)
	if s.lib == nil {
		return nil, genresByID
	}
	files, err := s.st.BookFilesByIDs(ctx, ids)
	if err != nil || len(files) == 0 {
		return nil, genresByID
	}
	metas := make(map[int64]*library.FB2Meta, len(files))
	var mu sync.Mutex
	g, _ := errgroup.WithContext(ctx)
	g.SetLimit(8)
	for _, f := range files {
		f := f
		g.Go(func() error {
			if m, err := s.lib.Meta(f.Folder, f.File, f.Ext); err == nil && m != nil {
				mu.Lock()
				metas[f.ID] = m
				mu.Unlock()
			}
			return nil
		})
	}
	_ = g.Wait()
	return metas, genresByID
}

// acquisitionFeed builds a paginated book-list feed enriched with annotations,
// genres, covers, and Dublin Core metadata for KOReader and other OPDS clients.
func (s *Server) acquisitionFeed(r *http.Request, id, title, baseHref string, page int, books []store.Book, hasMore bool) *opdsFeed {
	feed := &opdsFeed{ID: id, Title: title}
	feed.Links = append(feed.Links, opdsLink{Rel: "self", Href: pageHref(baseHref, page), Type: opdsAcqType})
	if hasMore {
		feed.Links = append(feed.Links, opdsLink{Rel: "next", Href: pageHref(baseHref, page+1), Type: opdsAcqType})
	}
	if page > 0 {
		feed.Links = append(feed.Links, opdsLink{Rel: "previous", Href: pageHref(baseHref, page-1), Type: opdsAcqType})
	}
	lang := reqLang(r)
	metas, genresByID := s.loadOpdsBookMeta(r.Context(), books)
	for _, b := range books {
		feed.Entries = append(feed.Entries, opdsBookEntry(b, metas[b.ID], genresByID[b.ID], lang))
	}
	return feed
}

func pageHref(base string, page int) string {
	if page <= 0 {
		return base
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%spage=%d", base, sep, page)
}

func opdsPage(r *http.Request) int {
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		if p > 10_000 {
			return 10_000
		}
		return p
	}
	return 0
}

// --- Handlers ---

// GET /opds — root navigation feed.
func (s *Server) handleOpdsRoot(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC().Format(time.RFC3339)
	name := s.st.GetMeta(r.Context(), "collection_name", "Полка")

	feed := &opdsFeed{ID: "urn:polka:root", Title: name}
	feed.Links = append(feed.Links, opdsLink{Rel: "self", Href: "/opds", Type: opdsNavType})

	lang := reqLang(r)
	entries := []struct {
		id, title, sub, href, typ string
	}{
		{"new", tr(lang, "opds.new"), tr(lang, "opds.new.sub"), "/opds/new", opdsAcqType},
		{"authors", tr(lang, "opds.authors"), tr(lang, "opds.authors.sub"), "/opds/authors", opdsNavType},
		{"series", tr(lang, "opds.series"), tr(lang, "opds.series.sub"), "/opds/series", opdsNavType},
		{"genres", tr(lang, "opds.genres"), tr(lang, "opds.genres.sub"), "/opds/genres", opdsNavType},
	}
	if s.currentUser(r) != nil {
		entries = append(entries,
			struct{ id, title, sub, href, typ string }{
				"reading", tr(lang, "opds.reading"), tr(lang, "opds.reading.sub"), "/opds/reading", opdsAcqType,
			},
			struct{ id, title, sub, href, typ string }{
				"finished", tr(lang, "opds.finished"), tr(lang, "opds.finished.sub"), "/opds/finished", opdsAcqType,
			},
			struct{ id, title, sub, href, typ string }{
				"lists", tr(lang, "opds.lists"), tr(lang, "opds.lists.sub"), "/opds/lists", opdsNavType,
			},
		)
	}
	if s.hasOpdsCollections(r.Context()) {
		entries = append(entries, struct {
			id, title, sub, href, typ string
		}{"collections", tr(lang, "opds.collections"), tr(lang, "opds.collections.sub"), "/opds/collections", opdsNavType})
	}
	for _, e := range entries {
		feed.Entries = append(feed.Entries, opdsEntry{
			Title:   e.title,
			ID:      "urn:polka:nav:" + e.id,
			Updated: now,
			Content: &opdsContent{Type: "text", Text: e.sub},
			Links:   []opdsLink{{Href: e.href, Type: e.typ}},
		})
	}
	s.writeFeed(w, feed)
}

// opdsBaseURL is the absolute prefix (scheme://host) for links that must be
// absolute: mobile OPDS clients (MoonReader etc.) often fail to resolve a
// relative OpenSearch template.
func (s *Server) opdsBaseURL(r *http.Request) string {
	scheme := "http"
	if s.requestIsSecure(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

type openSearchDesc struct {
	XMLName        xml.Name      `xml:"OpenSearchDescription"`
	Xmlns          string        `xml:"xmlns,attr"`
	ShortName      string        `xml:"ShortName"`
	Description    string        `xml:"Description"`
	InputEncoding  string        `xml:"InputEncoding"`
	OutputEncoding string        `xml:"OutputEncoding"`
	URL            openSearchURL `xml:"Url"`
}

type openSearchURL struct {
	Type     string `xml:"type,attr"`
	Template string `xml:"template,attr"`
}

// GET /opds/opensearch — search description (XML-encoded to prevent injection).
func (s *Server) handleOpdsOpenSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", opdsSearchType)
	doc := openSearchDesc{
		Xmlns:          "http://a9.com/-/spec/opensearch/1.1/",
		ShortName:      "Полка",
		Description:    "Поиск книг по названию, автору и серии",
		InputEncoding:  "UTF-8",
		OutputEncoding: "UTF-8",
		URL: openSearchURL{
			Type:     "application/atom+xml;profile=opds-catalog;kind=acquisition",
			Template: s.opdsBaseURL(r) + "/opds/search?q={searchTerms}",
		},
	}
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(doc)
}

// GET /opds/new — new arrivals with pagination.
func (s *Server) handleOpdsNew(w http.ResponseWriter, r *http.Request) {
	page := opdsPage(r)
	books, _, err := s.st.ShelfBooks(r.Context(), "newest", opdsPageSize+1, page*opdsPageSize)
	if err != nil {
		s.apiError(w, err)
		return
	}
	hasMore := len(books) > opdsPageSize
	if hasMore {
		books = books[:opdsPageSize]
	}
	s.writeFeed(w, s.acquisitionFeed(r, "urn:polka:new", tr(reqLang(r), "opds.new"), "/opds/new", page, books, hasMore))
}

// GET /opds/genres — genre navigation.
func (s *Server) handleOpdsGenres(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.GenresWithCounts(r.Context())
	if err != nil {
		s.apiError(w, err)
		return
	}
	lang := reqLang(r)
	type namedGenre struct {
		store.GenreCount
		Name string
	}
	named := make([]namedGenre, 0, len(list))
	for _, g := range list {
		named = append(named, namedGenre{g, genres.NameLang(g.Code, lang)})
	}
	// Genres with a Russian name come first, raw codes go to the end.
	sort.Slice(named, func(i, j int) bool {
		ti, tj := named[i].Name != named[i].Code, named[j].Name != named[j].Code
		if ti != tj {
			return ti
		}
		return named[i].Name < named[j].Name
	})

	now := time.Now().UTC().Format(time.RFC3339)
	feed := &opdsFeed{ID: "urn:polka:genres", Title: tr(lang, "opds.genres")}
	feed.Links = append(feed.Links, opdsLink{Rel: "self", Href: "/opds/genres", Type: opdsNavType})
	for _, g := range named {
		feed.Entries = append(feed.Entries, opdsEntry{
			Title:   g.Name,
			ID:      "urn:polka:genre:" + g.Code,
			Updated: now,
			Content: &opdsContent{Type: "text", Text: tr(lang, "opds.books", g.Books)},
			Links:   []opdsLink{{Href: "/opds/genre/" + g.Code, Type: opdsAcqType}},
		})
	}
	s.writeFeed(w, feed)
}

// GET /opds/genre/{code} — books of a genre.
func (s *Server) handleOpdsGenre(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	page := opdsPage(r)
	books, _, err := s.st.ShelfBooks(r.Context(), "genre_"+code, opdsPageSize+1, page*opdsPageSize)
	if err != nil {
		s.apiError(w, err)
		return
	}
	hasMore := len(books) > opdsPageSize
	if hasMore {
		books = books[:opdsPageSize]
	}
	s.writeFeed(w, s.acquisitionFeed(r, "urn:polka:genre:"+code, genres.NameLang(code, reqLang(r)), "/opds/genre/"+code, page, books, hasMore))
}

// GET /opds/search?q= — search by title/author/series.
func (s *Server) handleOpdsSearch(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(strings.ReplaceAll(r.URL.Query().Get("q"), "+", " "))
	page := opdsPage(r)
	books, err := s.st.SearchBooks(r.Context(), query, opdsPageSize+1, page*opdsPageSize)
	if err != nil {
		s.apiError(w, err)
		return
	}
	hasMore := len(books) > opdsPageSize
	if hasMore {
		books = books[:opdsPageSize]
	}
	base := "/opds/search?q=" + url.QueryEscape(query)
	s.writeFeed(w, s.acquisitionFeed(r, "urn:polka:search", tr(reqLang(r), "opds.search", query), base, page, books, hasMore))
}

// GET /opds/reading — books with a reading position (login required).
func (s *Server) handleOpdsReading(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Polka", charset="UTF-8"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	progress, err := s.users.ListProgress(r.Context(), u.ID, opdsPageSize)
	if err != nil {
		s.apiError(w, err)
		return
	}
	ids := make([]int64, 0, len(progress))
	for _, p := range progress {
		ids = append(ids, p.BookID)
	}
	books, err := s.st.BooksByIDs(r.Context(), ids)
	if err != nil {
		s.apiError(w, err)
		return
	}
	s.writeFeed(w, s.acquisitionFeed(r, "urn:polka:reading", tr(reqLang(r), "opds.reading"), "/opds/reading", 0, books, false))
}

// GET /opds/finished — books marked as finished (login required, paginated).
func (s *Server) handleOpdsFinished(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Polka", charset="UTF-8"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	page := opdsPage(r)
	ids, err := s.users.FinishedBookIDs(r.Context(), u.ID, opdsPageSize+1, page*opdsPageSize)
	if err != nil {
		s.apiError(w, err)
		return
	}
	hasMore := len(ids) > opdsPageSize
	if hasMore {
		ids = ids[:opdsPageSize]
	}
	books, err := s.st.BooksByIDs(r.Context(), ids)
	if err != nil {
		s.apiError(w, err)
		return
	}
	s.writeFeed(w, s.acquisitionFeed(r, "urn:polka:finished", tr(reqLang(r), "opds.finished"), "/opds/finished", page, books, hasMore))
}

func opdsListTitle(l auth.List, lang string) string {
	if l.Builtin == auth.BuiltinWishlist {
		return tr(lang, "shelf.wishlist")
	}
	return l.Name
}

// GET /opds/lists — authenticated user's custom book shelves and wishlist.
func (s *Server) handleOpdsLists(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Polka", charset="UTF-8"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	lists, err := s.users.Lists(r.Context(), u.ID)
	if err != nil {
		s.apiError(w, err)
		return
	}
	lang := reqLang(r)
	now := time.Now().UTC().Format(time.RFC3339)
	feed := &opdsFeed{ID: "urn:polka:lists", Title: tr(lang, "opds.lists")}
	feed.Links = append(feed.Links, opdsLink{Rel: "self", Href: "/opds/lists", Type: opdsNavType})
	for _, l := range lists {
		feed.Entries = append(feed.Entries, opdsEntry{
			Title:   opdsListTitle(l, lang),
			ID:      fmt.Sprintf("urn:polka:list:%d", l.ID),
			Updated: now,
			Content: &opdsContent{Type: "text", Text: tr(lang, "opds.books", l.Books)},
			Links:   []opdsLink{{Href: fmt.Sprintf("/opds/lists/%d", l.ID), Type: opdsAcqType}},
		})
	}
	s.writeFeed(w, feed)
}

// GET /opds/lists/{id} — books on a user's custom shelf (paginated).
func (s *Server) handleOpdsListBooks(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Polka", charset="UTF-8"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	id, ok := listIDParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	list, err := s.users.GetList(r.Context(), u.ID, id)
	if err != nil {
		s.listError(w, err)
		return
	}
	page := opdsPage(r)
	ids, err := s.users.ListBookIDs(r.Context(), u.ID, id, opdsPageSize+1, page*opdsPageSize)
	if err != nil {
		s.listError(w, err)
		return
	}
	hasMore := len(ids) > opdsPageSize
	if hasMore {
		ids = ids[:opdsPageSize]
	}
	books, err := s.st.BooksByIDs(r.Context(), ids)
	if err != nil {
		s.apiError(w, err)
		return
	}
	title := opdsListTitle(*list, reqLang(r))
	base := fmt.Sprintf("/opds/lists/%d", id)
	s.writeFeed(w, s.acquisitionFeed(r, fmt.Sprintf("urn:polka:list:%d", id), title, base, page, books, hasMore))
}

func (s *Server) hasOpdsCollections(ctx context.Context) bool {
	if s.cols == nil {
		return false
	}
	list, err := s.cols.List(ctx)
	if err != nil {
		return false
	}
	disabled := s.disabledOrigins(ctx)
	for _, c := range list {
		if c.Matched > 0 && !disabled[c.Origin] {
			return true
		}
	}
	return false
}

// GET /opds/collections — curated and imported collection shelves.
func (s *Server) handleOpdsCollections(w http.ResponseWriter, r *http.Request) {
	lang := reqLang(r)
	now := time.Now().UTC().Format(time.RFC3339)
	feed := &opdsFeed{ID: "urn:polka:collections", Title: tr(lang, "opds.collections")}
	feed.Links = append(feed.Links, opdsLink{Rel: "self", Href: "/opds/collections", Type: opdsNavType})
	if s.cols != nil {
		list, err := s.cols.List(r.Context())
		if err != nil {
			s.collectionsError(w, err)
			return
		}
		disabled := s.disabledOrigins(r.Context())
		for _, c := range list {
			if c.Matched == 0 || disabled[c.Origin] {
				continue
			}
			sub := tr(lang, "shelf.collection.sub", c.Matched, c.Total)
			if c.Description != "" {
				sub = c.Description + " · " + sub
			}
			feed.Entries = append(feed.Entries, opdsEntry{
				Title:   c.Title,
				ID:      "urn:polka:collection:" + c.Slug,
				Updated: now,
				Content: &opdsContent{Type: "text", Text: sub},
				Links:   []opdsLink{{Href: "/opds/collections/" + url.PathEscape(c.Slug), Type: opdsAcqType}},
			})
		}
	}
	s.writeFeed(w, feed)
}

// GET /opds/collections/{slug} — books in a curated collection (paginated).
func (s *Server) handleOpdsCollectionBooks(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	page := opdsPage(r)
	books, title, err := s.collectionShelfBooks(r.Context(), slug, opdsPageSize+1, page*opdsPageSize)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.apiError(w, err)
		return
	}
	hasMore := len(books) > opdsPageSize
	if hasMore {
		books = books[:opdsPageSize]
	}
	base := "/opds/collections/" + url.PathEscape(slug)
	s.writeFeed(w, s.acquisitionFeed(r, "urn:polka:collection:"+slug, title, base, page, books, hasMore))
}

// --- Author and series navigation (alphabetical browse) ---

// opdsLetters — the A–Z buckets for browsing authors/series.
var opdsLetters = []string{
	"А", "Б", "В", "Г", "Д", "Е", "Ж", "З", "И", "К", "Л", "М", "Н", "О",
	"П", "Р", "С", "Т", "У", "Ф", "Х", "Ц", "Ч", "Ш", "Щ", "Э", "Ю", "Я",
	"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K", "L", "M", "N",
	"O", "P", "Q", "R", "S", "T", "U", "V", "W", "X", "Y", "Z",
}

// letterRange returns the [lo, hi) bounds for a single-letter bucket.
func letterRange(letter string) (lo, hi string, ok bool) {
	rs := []rune(letter)
	if len(rs) != 1 {
		return "", "", false
	}
	return string(rs[0]), string(rs[0] + 1), true
}

// opdsLetterFeed builds the A–Z navigation feed shared by authors/series.
func (s *Server) opdsLetterFeed(id, title, base string) *opdsFeed {
	now := time.Now().UTC().Format(time.RFC3339)
	feed := &opdsFeed{ID: id, Title: title}
	feed.Links = append(feed.Links, opdsLink{Rel: "self", Href: base, Type: opdsNavType})
	for _, l := range opdsLetters {
		feed.Entries = append(feed.Entries, opdsEntry{
			Title:   l,
			ID:      id + ":" + l,
			Updated: now,
			Links:   []opdsLink{{Href: base + "/" + url.PathEscape(l), Type: opdsNavType}},
		})
	}
	return feed
}

// GET /opds/authors — letters.
func (s *Server) handleOpdsAuthors(w http.ResponseWriter, r *http.Request) {
	s.writeFeed(w, s.opdsLetterFeed("urn:polka:authors", tr(reqLang(r), "opds.authors"), "/opds/authors"))
}

// GET /opds/series — letters.
func (s *Server) handleOpdsSeriesList(w http.ResponseWriter, r *http.Request) {
	s.writeFeed(w, s.opdsLetterFeed("urn:polka:series", tr(reqLang(r), "opds.series"), "/opds/series"))
}

const opdsBrowsePage = 60

// GET /opds/authors/{letter} — authors for a letter, paginated.
func (s *Server) handleOpdsAuthorLetter(w http.ResponseWriter, r *http.Request) {
	letter := r.PathValue("letter")
	lo, hi, ok := letterRange(letter)
	if !ok {
		http.NotFound(w, r)
		return
	}
	lang := reqLang(r)
	page := opdsPage(r)
	authors, err := s.st.AuthorsByPrefix(r.Context(), lo, hi, opdsBrowsePage+1, page*opdsBrowsePage)
	if err != nil {
		s.apiError(w, err)
		return
	}
	hasMore := len(authors) > opdsBrowsePage
	if hasMore {
		authors = authors[:opdsBrowsePage]
	}
	base := "/opds/authors/" + url.PathEscape(letter)
	now := time.Now().UTC().Format(time.RFC3339)
	feed := &opdsFeed{ID: "urn:polka:authors:" + letter, Title: letter}
	feed.Links = append(feed.Links, opdsLink{Rel: "self", Href: pageHref(base, page), Type: opdsNavType})
	if hasMore {
		feed.Links = append(feed.Links, opdsLink{Rel: "next", Href: pageHref(base, page+1), Type: opdsNavType})
	}
	for _, a := range authors {
		feed.Entries = append(feed.Entries, opdsEntry{
			Title:   a.Name,
			ID:      fmt.Sprintf("urn:polka:author:%d", a.ID),
			Updated: now,
			Content: &opdsContent{Type: "text", Text: tr(lang, "opds.books", a.Books)},
			Links:   []opdsLink{{Href: fmt.Sprintf("/opds/author/%d", a.ID), Type: opdsAcqType}},
		})
	}
	s.writeFeed(w, feed)
}

// GET /opds/author/{id} — books by an author.
func (s *Server) handleOpdsAuthor(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	books, name, err := s.st.AuthorBooks(r.Context(), id)
	if err != nil {
		s.apiError(w, err)
		return
	}
	s.writeFeed(w, s.acquisitionFeed(r, fmt.Sprintf("urn:polka:author:%d", id), name, fmt.Sprintf("/opds/author/%d", id), 0, books, false))
}

// GET /opds/series/{letter} — series for a letter.
func (s *Server) handleOpdsSeriesLetter(w http.ResponseWriter, r *http.Request) {
	letter := r.PathValue("letter")
	lo, hi, ok := letterRange(letter)
	if !ok {
		http.NotFound(w, r)
		return
	}
	lang := reqLang(r)
	page := opdsPage(r)
	series, err := s.st.SeriesByPrefix(r.Context(), lo, hi, opdsBrowsePage+1, page*opdsBrowsePage)
	if err != nil {
		s.apiError(w, err)
		return
	}
	hasMore := len(series) > opdsBrowsePage
	if hasMore {
		series = series[:opdsBrowsePage]
	}
	base := "/opds/series/" + url.PathEscape(letter)
	now := time.Now().UTC().Format(time.RFC3339)
	feed := &opdsFeed{ID: "urn:polka:series:" + letter, Title: letter}
	feed.Links = append(feed.Links, opdsLink{Rel: "self", Href: pageHref(base, page), Type: opdsNavType})
	if hasMore {
		feed.Links = append(feed.Links, opdsLink{Rel: "next", Href: pageHref(base, page+1), Type: opdsNavType})
	}
	for _, se := range series {
		feed.Entries = append(feed.Entries, opdsEntry{
			Title:   se.Title,
			ID:      fmt.Sprintf("urn:polka:seriesbooks:%d", se.ID),
			Updated: now,
			Content: &opdsContent{Type: "text", Text: tr(lang, "opds.books", se.Books)},
			Links:   []opdsLink{{Href: fmt.Sprintf("/opds/series/id/%d", se.ID), Type: opdsAcqType}},
		})
	}
	s.writeFeed(w, feed)
}

// GET /opds/series/id/{id} — books in a series.
func (s *Server) handleOpdsSeriesOne(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	books, title, err := s.st.SeriesBooks(r.Context(), id)
	if err != nil {
		s.apiError(w, err)
		return
	}
	s.writeFeed(w, s.acquisitionFeed(r, fmt.Sprintf("urn:polka:seriesbooks:%d", id), title, fmt.Sprintf("/opds/series/id/%d", id), 0, books, false))
}
