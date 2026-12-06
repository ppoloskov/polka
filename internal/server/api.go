package server

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/vestigiumincaligne/polka/internal/genres"
	"github.com/vestigiumincaligne/polka/internal/library"
	"github.com/vestigiumincaligne/polka/internal/store"
)

// bookJSON converts a book to the format expected by the frontend.
func bookJSON(b store.Book) map[string]any {
	return map[string]any{
		"BookID":       b.ID,
		"Title":        b.Title,
		"AuthorsNames": b.AuthorNames,
		"AuthorIDs":    b.AuthorIDs,
		"Authors":      b.Authors,
		"SeriesTitle":  b.SeriesTitle,
		"SeqNumber":    b.SeqNumber,
		"Year":         b.Year,
		"LibRate":      b.LibRate,
		"Lang":         b.Lang,
	}
}

func booksJSON(books []store.Book) []map[string]any {
	out := make([]map[string]any, 0, len(books))
	for _, b := range books {
		out = append(out, bookJSON(b))
	}
	return out
}

func shelvesJSON(shelves []store.Shelf) []map[string]any {
	out := make([]map[string]any, 0, len(shelves))
	for _, sh := range shelves {
		out = append(out, map[string]any{
			"id":      sh.ID,
			"title":   sh.Title,
			"books":   booksJSON(sh.Books),
			"hasMore": sh.HasMore,
		})
	}
	return out
}

func intParam(r *http.Request, name string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil && v > 0 {
		if v > 500 {
			return 500
		}
		return v
	}
	return def
}

func idParam(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	return id, err == nil && id > 0
}

// searchParam: URL parameters encode a space as '+'.
func searchParam(r *http.Request) string {
	return strings.TrimSpace(strings.ReplaceAll(r.URL.Query().Get("search"), "+", " "))
}

func (s *Server) apiError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, library.ErrNoFile) {
		http.NotFound(w, nil)
		return
	}
	s.log.Error("api", "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// --- main/getBooks/* ---

func (s *Server) handleGetHomeShelves(w http.ResponseWriter, r *http.Request) {
	limit := intParam(r, "limit", 12)
	shelves, err := s.st.HomeShelves(r.Context(), limit)
	if err != nil {
		s.apiError(w, err)
		return
	}
	out := shelvesJSON(shelves)

	// Personal shelves on top: "Reading now", "Want to read",
	// then recommendations ("Continue series", "For you").
	if u := s.currentUser(r); u != nil {
		lang := reqLang(r)
		var personal []map[string]any
		if reading := s.readingShelf(r, u.ID, limit); len(reading) > 0 {
			personal = append(personal, map[string]any{
				"id": "reading", "title": tr(lang, "shelf.reading"), "books": reading, "hasMore": false,
			})
		}
		if wishlist := s.wishlistShelf(r, u.ID, limit); wishlist != nil {
			wishlist["title"] = tr(lang, "shelf.wishlist")
			personal = append(personal, wishlist)
		}
		personal = append(personal, s.recShelves(r, u.ID, limit)...)
		out = append(personal, out...)
		if finished := s.finishedShelf(r, u.ID, limit); finished != nil {
			finished["title"] = tr(lang, "shelf.finished")
			out = append(out, finished)
		}
	}
	// Collections ("100 books by Forbes"…) go between personal and shared shelves.
	if cs := s.collectionShelves(r, limit); len(cs) > 0 {
		split := len(out) - len(shelves)
		out = append(append(append([]map[string]any{}, out[:split]...), cs...), out[split:]...)
	}
	writeJSON(w, map[string]any{"shelves": out})
}

// wishlistShelf is the "Want to read" shelf, if it has any books.
func (s *Server) wishlistShelf(r *http.Request, userID int64, limit int) map[string]any {
	wl, err := s.users.Wishlist(r.Context(), userID)
	if err != nil {
		return nil
	}
	ids, err := s.users.ListBookIDs(r.Context(), userID, wl.ID, limit+1, 0)
	if err != nil || len(ids) == 0 {
		return nil
	}
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	books, err := s.st.BooksByIDs(r.Context(), ids)
	if err != nil || len(books) == 0 {
		return nil
	}
	return map[string]any{
		"id": "wishlist", "title": wl.Name, "books": booksJSON(books), "hasMore": hasMore,
	}
}

// finishedShelf is the "Finished" shelf, if the user has any finished books.
func (s *Server) finishedShelf(r *http.Request, userID int64, limit int) map[string]any {
	ids, err := s.users.FinishedBookIDs(r.Context(), userID, limit+1, 0)
	if err != nil || len(ids) == 0 {
		return nil
	}
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	books, err := s.st.BooksByIDs(r.Context(), ids)
	if err != nil || len(books) == 0 {
		return nil
	}
	return map[string]any{
		"id": "finished", "title": "Finished", "books": booksJSON(books), "hasMore": hasMore,
	}
}

// readingShelf returns books from reading progress with the fraction read.
func (s *Server) readingShelf(r *http.Request, userID int64, limit int) []map[string]any {
	progress, err := s.users.ListProgress(r.Context(), userID, limit)
	if err != nil || len(progress) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(progress))
	overall := make(map[int64]float64, len(progress))
	for _, p := range progress {
		ids = append(ids, p.BookID)
		overall[p.BookID] = p.Overall
	}
	books, err := s.st.BooksByIDs(r.Context(), ids)
	if err != nil {
		s.log.Warn("reading shelf", "error", err)
		return nil
	}
	out := make([]map[string]any, 0, len(books))
	for _, b := range books {
		j := bookJSON(b)
		j["ReadingProgress"] = overall[b.ID]
		out = append(out, j)
	}
	return out
}

func (s *Server) handleGetCatalogShelves(w http.ResponseWriter, r *http.Request) {
	shelves, err := s.st.CatalogShelves(r.Context(), intParam(r, "count", 6), intParam(r, "limit", 12))
	if err != nil {
		s.apiError(w, err)
		return
	}
	lang := reqLang(r)
	for i := range shelves {
		shelves[i].Title = genres.NameLang(strings.TrimPrefix(shelves[i].Title, "genre_"), lang)
	}
	writeJSON(w, map[string]any{"shelves": shelvesJSON(shelves)})
}

func (s *Server) handleGetShelfBooks(w http.ResponseWriter, r *http.Request) {
	shelfID := r.URL.Query().Get("shelfId")
	limit := intParam(r, "limit", 60)
	offset := 0
	if v, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && v > 0 {
		offset = v
	}
	var books []store.Book
	var title string
	var err error
	if slug, ok := strings.CutPrefix(shelfID, collectionShelfPrefix); ok {
		books, title, err = s.collectionShelfBooks(r.Context(), slug, limit+1, offset)
	} else if shelfID == "finished" {
		if u := s.currentUser(r); u != nil {
			ids, ferr := s.users.FinishedBookIDs(r.Context(), u.ID, limit+1, offset)
			if ferr != nil {
				err = ferr
			} else {
				books, err = s.st.BooksByIDs(r.Context(), ids)
			}
			title = tr(reqLang(r), "shelf.finished")
		}
	} else {
		books, title, err = s.st.ShelfBooks(r.Context(), shelfID, limit+1, offset)
	}
	if err != nil {
		s.apiError(w, err)
		return
	}
	hasMore := len(books) > limit
	if hasMore {
		books = books[:limit]
	}
	if strings.HasPrefix(shelfID, "genre_") {
		title = genres.NameLang(strings.TrimPrefix(shelfID, "genre_"), reqLang(r))
	}
	writeJSON(w, map[string]any{
		"titlesList": booksJSON(books),
		"title":      title,
		"hasMore":    hasMore,
		"nextOffset": offset + len(books),
	})
}

// GET /main/getBooks/getBooksByIds?ids=1,2,3 — book cards by id
// (used by desktop clients for books from lists).
func (s *Server) handleGetBooksByIDs(w http.ResponseWriter, r *http.Request) {
	var ids []int64
	for _, part := range strings.Split(r.URL.Query().Get("ids"), ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > 500 {
		http.Error(w, "ids: from 1 to 500 book ids", http.StatusBadRequest)
		return
	}
	books, err := s.st.BooksByIDs(r.Context(), ids)
	if err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{"titlesList": booksJSON(books)})
}

func (s *Server) handleGetSearchStats(w http.ResponseWriter, r *http.Request) {
	query := searchParam(r)
	if store.LooksLikeISBN(query) {
		writeJSON(w, map[string]any{"searchStats": map[string]int{
			"bookTitles": len(s.isbnBooks(r, query)), "authors": 0, "bookSeries": 0, "genres": 0,
		}})
		return
	}
	stats, err := s.st.SearchStats(r.Context(), query)
	if err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{"searchStats": map[string]int{
		"bookTitles": stats.BookTitles,
		"authors":    stats.Authors,
		"bookSeries": stats.BookSeries,
		"genres":     len(s.searchGenres(r, query)),
	}})
}

func (s *Server) handleGetSearchTitles(w http.ResponseWriter, r *http.Request) {
	query := searchParam(r)
	if store.LooksLikeISBN(query) {
		writeJSON(w, map[string]any{"titlesList": booksJSON(s.isbnBooks(r, query))})
		return
	}
	books, err := s.st.SearchTitles(r.Context(), query, 250)
	if err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{"titlesList": booksJSON(books)})
}

func (s *Server) handleGetSearchAuthors(w http.ResponseWriter, r *http.Request) {
	authors, err := s.st.SearchAuthors(r.Context(), searchParam(r), 250)
	if err != nil {
		s.apiError(w, err)
		return
	}
	list := make([]map[string]any, 0, len(authors))
	for _, a := range authors {
		list = append(list, map[string]any{"AuthorID": a.ID, "Authors": a.Name, "Books": a.Books})
	}
	writeJSON(w, map[string]any{"authorsList": list})
}

func (s *Server) handleGetSearchSeries(w http.ResponseWriter, r *http.Request) {
	series, err := s.st.SearchSeries(r.Context(), searchParam(r), 250)
	if err != nil {
		s.apiError(w, err)
		return
	}
	list := make([]map[string]any, 0, len(series))
	for _, e := range series {
		list = append(list, map[string]any{"SeriesID": e.ID, "SeriesTitle": e.Title, "Books": e.Books})
	}
	writeJSON(w, map[string]any{"seriesList": list})
}

func (s *Server) handleGetAuthorBooks(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(r, "selectedItemID")
	if !ok {
		http.Error(w, "selectedItemID required", http.StatusBadRequest)
		return
	}
	books, name, err := s.st.AuthorBooks(r.Context(), id)
	if err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{"titlesList": booksJSON(books), "title": name})
}

func (s *Server) handleGetSeriesBooks(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(r, "selectedItemID")
	if !ok {
		http.Error(w, "selectedItemID required", http.StatusBadRequest)
		return
	}
	books, title, err := s.st.SeriesBooks(r.Context(), id)
	if err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{"titlesList": booksJSON(books), "title": title})
}

func (s *Server) handleGetBookForm(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(r, "selectedItemID")
	if !ok {
		http.Error(w, "selectedItemID required", http.StatusBadRequest)
		return
	}
	d, err := s.st.BookDetails(r.Context(), id)
	if err != nil {
		s.apiError(w, err)
		return
	}

	genreNames := make([]string, 0, len(d.Genres))
	genreList := make([]map[string]any, 0, len(d.Genres))
	for _, code := range d.Genres {
		name := genres.NameLang(code, reqLang(r))
		genreNames = append(genreNames, name)
		genreList = append(genreList, map[string]any{"code": code, "name": name})
	}

	authors := make([]map[string]any, 0, len(d.Authors))
	for _, a := range d.Authors {
		authors = append(authors, map[string]any{
			"AuthorID": a.ID,
			"LastName": a.Last, "FirstName": a.First, "MiddleName": a.Middle,
		})
	}

	resp := map[string]any{
		"bookForm": map[string]any{
			"BookID":       d.ID,
			"Title":        d.Title,
			"AuthorsNames": d.AuthorNames,
			"LibRate":      d.LibRate,
			"BookSize":     d.Size,
			"Genres":       strings.Join(genreNames, ", "),
			"Ext":          "." + d.Ext,
			"FileName":     d.File,
		},
		"authors":    authors,
		"genresList": genreList,
		"annotation": "",
	}

	// Polka's internal ratings: overall and the current user's.
	if avg, count, err := s.users.BookRating(r.Context(), d.ID); err == nil {
		resp["polkaRating"] = map[string]any{"rating": avg, "count": count}
	}
	if u := s.currentUser(r); u != nil {
		resp["userRating"] = s.users.UserRating(r.Context(), u.ID, d.ID)
		if listIDs, err := s.users.BookListIDs(r.Context(), u.ID, d.ID); err == nil {
			resp["bookListIds"] = listIDs
		}
		if fin, err := s.users.IsFinished(r.Context(), u.ID, d.ID); err == nil {
			resp["finished"] = fin
		}
		if prog, err := s.users.GetProgress(r.Context(), u.ID, d.ID); err == nil {
			resp["hasProgress"] = true
			resp["readingProgress"] = prog.Overall
		}
	}

	if s.lib != nil {
		if meta, err := s.lib.Meta(d.Folder, d.File, d.Ext); err == nil {
			resp["annotation"] = meta.AnnotationHTML
			resp["publisher"] = meta.Publisher
			resp["city"] = meta.City
			resp["year"] = meta.Year
			resp["isbn"] = meta.ISBN
			// Lazy indexing: the ISBN from the file becomes searchable.
			s.st.SetBookISBN(r.Context(), d.ID, meta.ISBN)
			if len(meta.Sequences) > 0 {
				var refs []store.SeriesRef
				for _, sequence := range meta.Sequences {
					refs = append(refs, store.SeriesRef{Title: sequence.Name, SeqNumber: sequence.Number})
				}
				if err := s.st.AddBookSeries(r.Context(), d.ID, refs); err != nil {
					s.log.Warn("book series", "book", d.ID, "error", err)
				} else if refs, err := s.st.BookSeries(r.Context(), d.ID); err == nil {
					d.Series = refs
				}
			}
		} else if !errors.Is(err, library.ErrNoFile) {
			s.log.Warn("fb2 meta", "book", d.ID, "error", err)
		}
	}
	seriesList := make([]map[string]any, 0, len(d.Series))
	for _, sr := range d.Series {
		seriesList = append(seriesList, map[string]any{
			"SeriesID": sr.ID, "SeriesTitle": sr.Title, "SeqNumber": sr.SeqNumber,
		})
	}

	resp["series"] = seriesList
	writeJSON(w, resp)
}

// --- Images/* ---

func (s *Server) bookFileOr404(w http.ResponseWriter, r *http.Request) *store.BookFile {
	if s.lib == nil {
		http.Error(w, "library dir is not configured", http.StatusNotFound)
		return nil
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return nil
	}
	f, err := s.st.BookFile(r.Context(), id)
	if err != nil {
		s.apiError(w, err)
		return nil
	}
	return f
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	f := s.bookFileOr404(w, r)
	if f == nil {
		return
	}
	data, _, err := s.lib.Cover(f.ID, f.Folder, f.File, f.Ext)
	if err != nil {
		s.log.Info("no cover", "book", f.ID, "folder", f.Folder, "file", f.File, "error", err)
		s.apiError(w, err)
		return
	}
	serveSafeImage(w, r, data, "private, no-cache, must-revalidate")
}

func formatDisposition(disp, filename string) string {
	clean := strings.NewReplacer("\r", "", "\n", "", "/", "_", "\\", "_").Replace(filename)
	if clean == "" {
		clean = "book"
	}
	if v := mime.FormatMediaType(disp, map[string]string{"filename": clean}); v != "" {
		return v
	}
	return disp
}

// downloadFilename builds a human-readable filename:
// "Author - Series NN - Title.ext" (omitting empty segments and sanitizing
// characters forbidden on common filesystems).
func downloadFilename(f *store.BookFile, ext string) string {
	var parts []string
	if a := strings.TrimSpace(f.AuthorNames); a != "" {
		parts = append(parts, a)
	}
	if s := strings.TrimSpace(f.SeriesTitle); s != "" {
		if f.SeqNumber > 0 {
			parts = append(parts, fmt.Sprintf("%s %02d", s, f.SeqNumber))
		} else {
			parts = append(parts, s)
		}
	}
	if t := strings.TrimSpace(f.Title); t != "" {
		parts = append(parts, t)
	}
	base := strings.Join(parts, " - ")
	if base == "" {
		base = f.File
	}
	base = sanitizeFileName(base)
	if runes := []rune(base); len(runes) > 180 {
		base = strings.TrimSpace(string(runes[:180]))
	}
	if base == "" {
		base = "book"
	}
	if ext != "" {
		return base + "." + strings.TrimPrefix(ext, ".")
	}
	return base
}

func (s *Server) handleBookDownload(w http.ResponseWriter, r *http.Request) {
	f := s.bookFileOr404(w, r)
	if f == nil {
		return
	}
	rc, size, err := s.lib.OpenForDownload(f.Folder, f.File, f.Ext)
	if err != nil {
		s.apiError(w, err)
		return
	}
	defer rc.Close()

	disposition := "attachment"
	// Only PDF is allowed inline (for pdf.js); serving XML/FB2 inline risks active XML rendering.
	if r.URL.Query().Get("inline") == "1" && strings.EqualFold(f.Ext, "pdf") {
		disposition = "inline"
	}
	fname := downloadFilename(f, f.Ext)
	w.Header().Set("Content-Type", contentTypeFor(f.Ext))
	w.Header().Set("Content-Disposition", formatDisposition(disposition, fname))
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	tee := &digestTee{}
	copied, _ := io.Copy(io.MultiWriter(w, tee), rc)
	s.recordDigest(tee, f.ID, size, copied)
	if copied == size && copied > 0 {
		titleName := sanitizeFileName(f.Title)
		s.recordFilenameDigest(f.ID,
			fname,
			f.File+"."+f.Ext,
			f.Title+"."+f.Ext,
			titleName+"."+f.Ext,
		)
	}
}

func (s *Server) handleBookZip(w http.ResponseWriter, r *http.Request) {
	f := s.bookFileOr404(w, r)
	if f == nil {
		return
	}
	rc, size, err := s.lib.OpenForDownload(f.Folder, f.File, f.Ext)
	if err != nil {
		s.apiError(w, err)
		return
	}
	defer rc.Close()
	if size > 64<<20 {
		http.Error(w, "book too large to zip in memory", http.StatusRequestEntityTooLarge)
		return
	}

	innerName := downloadFilename(f, f.Ext)
	zipName := downloadFilename(f, f.Ext+".zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	tee := &digestTee{}
	entry, err := zw.Create(innerName)
	var copied int64
	if err == nil {
		copied, err = io.Copy(io.MultiWriter(entry, tee), io.LimitReader(rc, 64<<20))
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		s.log.Warn("zip stream", "book", f.ID, "error", err)
		s.apiError(w, err)
		return
	}
	s.recordDigest(tee, f.ID, size, copied)
	s.recordBytesDigest(f.ID, buf.Bytes())
	titleName := sanitizeFileName(f.Title)
	s.recordFilenameDigest(f.ID,
		zipName,
		innerName,
		f.File+"."+f.Ext+".zip",
		f.File+"."+f.Ext,
		f.Title+"."+f.Ext+".zip",
		f.Title+"."+f.Ext,
		titleName+"."+f.Ext+".zip",
		titleName+"."+f.Ext,
	)

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", formatDisposition("attachment", zipName))
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleBookCompact(w http.ResponseWriter, r *http.Request) {
	f := s.bookFileOr404(w, r)
	if f == nil {
		return
	}
	if !strings.EqualFold(f.Ext, "fb2") {
		http.NotFound(w, r)
		return
	}
	rc, _, err := s.lib.Open(f.Folder, f.File, f.Ext)
	if err != nil {
		s.apiError(w, err)
		return
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, 64<<20))
	if err != nil {
		s.apiError(w, err)
		return
	}
	compact := library.StripBinaries(data)
	w.Header().Set("Content-Type", contentTypeFor("fb2"))
	w.Header().Set("Content-Disposition", formatDisposition("attachment", downloadFilename(f, "compact.fb2")))
	_, _ = w.Write(compact)
}

func contentTypeFor(ext string) string {
	switch strings.ToLower(ext) {
	case "fb2":
		return "application/x-fictionbook+xml; charset=utf-8"
	case "epub":
		return "application/epub+zip"
	case "pdf":
		return "application/pdf"
	case "djvu":
		return "image/vnd.djvu"
	case "txt":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}
