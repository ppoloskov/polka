package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/vestigiumincaligne/polka/internal/auth"
	"github.com/vestigiumincaligne/polka/internal/library"
	"golang.org/x/net/html"
	"golang.org/x/sync/singleflight"
)

const readerCacheSize = 8

type readerCache struct {
	entries *lru.Cache[int64, *library.FB2Text]
	sf      singleflight.Group
}

func newReaderCache() *readerCache {
	c, _ := lru.New[int64, *library.FB2Text](readerCacheSize)
	return &readerCache{entries: c}
}

func (c *readerCache) get(id int64) *library.FB2Text {
	if c == nil || c.entries == nil {
		return nil
	}
	v, _ := c.entries.Get(id)
	return v
}

func (c *readerCache) put(id int64, text *library.FB2Text) {
	if c == nil || c.entries == nil {
		return
	}
	c.entries.Add(id, text)
}

func (c *readerCache) purge() {
	if c != nil && c.entries != nil {
		c.entries.Purge()
	}
}

func (s *Server) bookText(r *http.Request, bookID int64) (*library.FB2Text, error) {
	if text := s.reader.get(bookID); text != nil {
		return text, nil
	}
	v, err, _ := s.reader.sf.Do(strconv.FormatInt(bookID, 10), func() (any, error) {
		if text := s.reader.get(bookID); text != nil {
			return text, nil
		}
		f, err := s.st.BookFile(r.Context(), bookID)
		if err != nil {
			return nil, err
		}
		imgURL := func(id string) string {
			return fmt.Sprintf("/api/v1/read/%d/img/%s", bookID, url.PathEscape(id))
		}
		var text *library.FB2Text
		if strings.EqualFold(f.Ext, "fb2") {
			rc, size, openErr := s.lib.Open(f.Folder, f.File, f.Ext)
			if openErr != nil {
				return nil, openErr
			}
			defer rc.Close()
			tee := &digestTee{}
			text, err = library.ParseFB2Text(io.TeeReader(rc, tee), imgURL)
			if err == nil {
				_, err = io.Copy(tee, rc)
				if err == nil && tee.pos == size {
					text.Digest = tee.digest()
					if derr := s.st.SetBookDigest(r.Context(), text.Digest, bookID); derr != nil {
						s.log.Warn("save book digest", "book", bookID, "error", derr)
					}
				}
			}
		} else {
			text, err = s.lib.Text(f.Folder, f.File, f.Ext, imgURL)
		}
		if err != nil {
			return nil, err
		}
		s.reader.put(bookID, text)
		return text, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*library.FB2Text), nil
}

func (s *Server) readerBookID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if s.lib == nil {
		http.Error(w, "library dir is not configured", http.StatusNotFound)
		return 0, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}

// GET /api/v1/read/{id} — table of contents and footnotes.
func (s *Server) handleReadMeta(w http.ResponseWriter, r *http.Request) {
	bookID, ok := s.readerBookID(w, r)
	if !ok {
		return
	}
	d, err := s.st.BookDetails(r.Context(), bookID)
	if err != nil {
		s.apiError(w, err)
		return
	}

	format := strings.ToLower(d.Ext)
	switch format {
	case "fb2", "txt", "epub":
		// chapters are rendered by our reader — continue below
	case "pdf":
		// rendered by a browser engine (pdf.js) from the file
		writeJSON(w, map[string]any{
			"bookId":  bookID,
			"format":  format,
			"title":   d.Title,
			"authors": d.AuthorNames,
			"fileUrl": fmt.Sprintf("/Images/fb2/%d?inline=1", bookID),
		})
		return
	default:
		http.Error(w, "online reading is not available for this format", http.StatusUnsupportedMediaType)
		return
	}

	text, err := s.bookText(r, bookID)
	if err != nil {
		s.log.Warn("read book failed", "book", bookID, "error", err)
		s.apiError(w, err)
		return
	}

	lang := reqLang(r)
	chapters := make([]map[string]any, 0, len(text.Chapters))
	for i, ch := range text.Chapters {
		title := ch.Title
		if title == "" {
			if i == 0 {
				title = tr(lang, "reader.start")
			} else {
				title = tr(lang, "reader.chapter", i+1)
			}
		}
		chapters = append(chapters, map[string]any{"index": i, "title": title, "size": len(ch.HTML)})
	}
	writeJSON(w, map[string]any{
		"bookId":   bookID,
		"format":   format,
		"title":    d.Title,
		"authors":  d.AuthorNames,
		"lang":     d.Lang,
		"chapters": chapters,
		"notes":    text.Notes,
		"digest":   text.Digest,
	})
}

// GET /api/v1/read/{id}/chapter/{n} — HTML of a single chapter.
func (s *Server) handleReadChapter(w http.ResponseWriter, r *http.Request) {
	bookID, ok := s.readerBookID(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	text, err := s.bookText(r, bookID)
	if err != nil {
		s.log.Warn("read book failed", "book", bookID, "error", err)
		s.apiError(w, err)
		return
	}
	if n < 0 || n >= len(text.Chapters) {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, map[string]any{
		"index":     n,
		"total":     len(text.Chapters),
		"title":     text.Chapters[n].Title,
		"titleHtml": text.Chapters[n].TitleHTML,
		"html":      text.Chapters[n].HTML,
	})
}

// GET /api/v1/read/{id}/search?q= — find the query in the book text.
func (s *Server) handleReadSearch(w http.ResponseWriter, r *http.Request) {
	bookID, ok := s.readerBookID(w, r)
	if !ok {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" || len(query) > 100 {
		http.Error(w, "invalid query", http.StatusBadRequest)
		return
	}
	text, err := s.bookText(r, bookID)
	if err != nil {
		s.log.Warn("read book failed", "book", bookID, "error", err)
		s.apiError(w, err)
		return
	}
	needle := strings.ToLower(query)
	matches := make([]map[string]any, 0, 4)
	total := 0
	for i, ch := range text.Chapters {
		plain, lower := chapterPlainText(ch.HTML)
		count, snippet := countMatches(lower, needle, plain)
		if count == 0 {
			continue
		}
		title := ch.Title
		if title == "" {
			title = tr(reqLang(r), "reader.chapter", i+1)
		}
		matches = append(matches, map[string]any{
			"index":   i,
			"title":   title,
			"count":   count,
			"snippet": snippet,
		})
		total += count
	}
	writeJSON(w, map[string]any{"matches": matches, "total": total})
}

func chapterPlainText(htmlStr string) (text, lower string) {
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return "", ""
	}
	var sb strings.Builder
	inline := map[string]bool{"em": true, "strong": true, "a": true, "i": true, "b": true, "u": true, "s": true, "small": true, "sub": true, "sup": true, "span": true}
	var walk func(*html.Node)
	separate := func() { sb.WriteByte(' ') }
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
			return
		}
		if n.Type != html.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			return
		}
		if !inline[n.Data] {
			separate()
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if !inline[n.Data] {
			separate()
		}
	}
	walk(doc)
	text = strings.Join(strings.Fields(sb.String()), " ")
	return text, strings.ToLower(text)
}

func countMatches(lower, needle, plain string) (int, string) {
	count := 0
	first := -1
	for i := 0; ; {
		j := strings.Index(lower[i:], needle)
		if j < 0 {
			break
		}
		at := i + j
		if first < 0 {
			first = at
		}
		count++
		i = at + len(needle)
	}
	if count == 0 {
		return 0, ""
	}
	const ctx = 48
	lo, hi := first-ctx, first+len(needle)+ctx
	if lo < 0 {
		lo = 0
	} else {
		for lo > 0 && plain[lo] != ' ' {
			lo--
		}
		if lo > 0 {
			lo++
		}
	}
	if hi > len(plain) {
		hi = len(plain)
	} else {
		for hi < len(plain) && plain[hi] != ' ' {
			hi++
		}
	}
	return count, strings.TrimSpace(plain[lo:hi])
}

// GET/POST/DELETE /api/v1/read/{id}/bookmarks — saved positions of one book for the current user.
func (s *Server) handleReadBookmarks(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	bookID, ok := s.readerBookID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		bookmarks, err := s.users.Bookmarks(r.Context(), u.ID, bookID)
		if err != nil {
			s.apiError(w, err)
			return
		}
		writeJSON(w, map[string]any{"bookmarks": bookmarks})
	case http.MethodPost:
		var req struct {
			Chapter  int     `json:"chapter"`
			Position float64 `json:"position"`
			Locator  string  `json:"locator"`
			Label    string  `json:"label"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		if req.Chapter < 0 {
			http.Error(w, "invalid chapter", http.StatusBadRequest)
			return
		}
		if req.Position < 0 || req.Position > 1 {
			req.Position = 0
		}
		if len(req.Label) > 200 {
			req.Label = req.Label[:200]
		}
		b, err := s.users.AddBookmark(r.Context(), u.ID, bookID, req.Chapter, req.Position, req.Locator, req.Label)
		if err != nil {
			s.apiError(w, err)
			return
		}
		writeJSON(w, map[string]any{"bookmark": b})
	case http.MethodDelete:
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "invalid id", http.StatusBadRequest)
			return
		}
		if err := s.users.DeleteBookmark(r.Context(), u.ID, id); err != nil {
			s.apiError(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// GET /api/v1/read/{id}/img/{imgId} — an illustration from the book.
func (s *Server) handleReadImage(w http.ResponseWriter, r *http.Request) {
	bookID, ok := s.readerBookID(w, r)
	if !ok {
		return
	}
	imgID := r.PathValue("imgId")
	f, err := s.st.BookFile(r.Context(), bookID)
	if err != nil {
		s.apiError(w, err)
		return
	}
	data, _, err := s.lib.Binary(f.Folder, f.File, f.Ext, imgID)
	if err != nil {
		s.apiError(w, err)
		return
	}
	serveSafeImage(w, r, data, "private, max-age=86400")
}

// GET/POST /api/v1/read/{id}/progress — the user's reading position.
func (s *Server) handleReadProgress(w http.ResponseWriter, r *http.Request) {
	// Progress is user data: it does not need the library (sync-mode
	// clients read proxied books without one).
	bookID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	u := s.currentUser(r)
	if u == nil {
		// Public mode without login: the position is stored in the browser.
		writeJSON(w, map[string]any{"stored": false})
		return
	}

	if r.Method == http.MethodPost {
		var p auth.Progress
		var revision *int64
		var digest string
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&struct {
			Chapter  *int     `json:"chapter"`
			Position *float64 `json:"position"`
			Overall  *float64 `json:"progress"`
			Locator  *string  `json:"locator"`
			Revision **int64  `json:"revision"`
			Digest   *string  `json:"digest"`
		}{&p.Chapter, &p.Position, &p.Overall, &p.Locator, &revision, &digest}); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		if p.Position < 0 || p.Position > 1 || p.Overall < 0 || p.Overall > 1 || p.Chapter < 0 {
			http.Error(w, "invalid progress", http.StatusBadRequest)
			return
		}
		var ko *auth.KosyncProgress
		if p.Locator != "" && strings.HasPrefix(p.Locator, "/FictionBook") && s.lib != nil {
			text, err := s.bookText(r, bookID)
			if err != nil {
				s.apiError(w, err)
				return
			}
			if digest == "" || digest != text.Digest {
				http.Error(w, "book file changed; reopen the reader", http.StatusPreconditionFailed)
				return
			}
			locator, chapter, position, overall, ok := text.ResolveFB2Locator(p.Locator)
			if !ok {
				http.Error(w, "invalid FB2 location", http.StatusBadRequest)
				return
			}
			p.Locator, p.Chapter, p.Position, p.Overall = storeFB2Position(digest, locator), chapter, position, overall
			ko = &auth.KosyncProgress{Document: digest, Progress: locator, Percentage: overall, Device: "Polka web reader", DeviceID: "polka-web"}
		}
		savedRevision, err := s.users.SaveBridgedProgress(r.Context(), u.ID, bookID, p, revision, ko)
		if errors.Is(err, auth.ErrProgressConflict) {
			http.Error(w, "reading position changed", http.StatusConflict)
			return
		}
		if err != nil {
			s.apiError(w, err)
			return
		}
		writeJSON(w, map[string]any{"stored": true, "revision": savedRevision})
		return
	}

	p, err := s.users.GetProgress(r.Context(), u.ID, bookID)
	if err != nil {
		writeJSON(w, map[string]any{"stored": true, "chapter": 0, "position": 0, "progress": 0, "revision": 0})
		return
	}
	document, locator := readFB2Position(p.Locator)
	writeJSON(w, map[string]any{
		"stored": true, "chapter": p.Chapter, "position": p.Position,
		"progress": p.Overall, "locator": locator, "document": document, "revision": p.Revision,
	})
}

// DELETE /api/v1/read/{id}/progress — clears the user's saved reading position.
func (s *Server) handleClearProgress(w http.ResponseWriter, r *http.Request) {
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	bookID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.users.ClearProgress(r.Context(), u.ID, bookID); err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// POST /api/v1/books/{id}/finished {finished} — marks or unmarks a book as finished.
func (s *Server) handleFinishedToggle(w http.ResponseWriter, r *http.Request) {
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	bookID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Finished bool `json:"finished"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if err := s.users.SetFinished(r.Context(), u.ID, bookID, req.Finished); err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "finished": req.Finished})
}
