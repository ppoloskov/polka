package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

const opdsFB2 = `<?xml version="1.0" encoding="UTF-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description><title-info>
<genre>prose_classic</genre>
<author><first-name>Лев</first-name><last-name>Толстой</last-name></author>
<book-title>Война и мир</book-title>
<lang>ru</lang>
</title-info></description>
<body><section><p>Текст.</p></section></body>
</FictionBook>`

// OPDS clients (MoonReader) download and load covers over HTTP Basic. The
// /Images/* endpoints used to send a bare 401 without WWW-Authenticate, so
// the client looped on the password prompt. Verify a Basic challenge is sent
// without a cookie, and that Basic auth downloads the file.
func TestOpdsDownloadAuthChallenge(t *testing.T) {
	ts, client, _ := newManageServer(t)

	resp := uploadFiles(t, client, ts.URL+"/admin/books/upload", map[string][]byte{
		"voyna.fb2": []byte(opdsFB2),
	}, nil)
	var up map[string][]uploadResult
	json.NewDecoder(resp.Body).Decode(&up)
	resp.Body.Close()
	id := up["results"][0].BookID

	plain := &http.Client{}
	for _, path := range []string{"/Images/fb2/", "/Images/zip/", "/Images/covers/"} {
		r, _ := plain.Get(ts.URL + path + itoa64(id))
		r.Body.Close()
		if r.StatusCode != 401 || !strings.Contains(r.Header.Get("WWW-Authenticate"), "Basic") {
			t.Errorf("%s without auth -> %d %q, want 401 + Basic challenge",
				path, r.StatusCode, r.Header.Get("WWW-Authenticate"))
		}
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/Images/fb2/"+itoa64(id), nil)
	req.SetBasicAuth("admin", "secret123")
	r, err := plain.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("download with Basic -> %d", r.StatusCode)
	}

	// fb2.zip must be served with a Content-Length — otherwise MoonReader
	// hangs "at 100%" waiting for the size.
	zreq, _ := http.NewRequest(http.MethodGet, ts.URL+"/Images/zip/"+itoa64(id), nil)
	zreq.SetBasicAuth("admin", "secret123")
	zr, err := plain.Do(zreq)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(zr.Body)
	zr.Body.Close()
	if zr.ContentLength <= 0 || int(zr.ContentLength) != len(body) {
		t.Errorf("zip download Content-Length=%d, body=%d — want them equal and >0",
			zr.ContentLength, len(body))
	}
}

func TestOpdsCatalog(t *testing.T) {
	ts, client, _ := newManageServer(t)

	// Книга в библиотеке
	resp := uploadFiles(t, client, ts.URL+"/admin/books/upload", map[string][]byte{
		"voyna.fb2": []byte(opdsFB2),
	}, nil)
	var up map[string][]uploadResult
	json.NewDecoder(resp.Body).Decode(&up)
	resp.Body.Close()

	// Без аутентификации — 401 с приглашением Basic
	plain := &http.Client{}
	resp, _ = plain.Get(ts.URL + "/opds")
	resp.Body.Close()
	if resp.StatusCode != 401 || !strings.Contains(resp.Header.Get("WWW-Authenticate"), "Basic") {
		t.Fatalf("opds without auth -> %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	get := func(path string) string {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Accept-Language", "ru") // заголовки фидов проверяются по-русски
		req.SetBasicAuth("admin", "secret123")
		resp, err := plain.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s -> %d", path, resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}

	// Корень: навигация
	root := get("/opds")
	for _, want := range []string{"<feed", "Новинки", "/opds/new", "/opds/genres", "Читаю сейчас"} {
		if !strings.Contains(root, want) {
			t.Errorf("root feed missing %q", want)
		}
	}

	// Новинки: книга с ссылками на скачивание и обложку
	news := get("/opds/new")
	for _, want := range []string{
		"Война и мир",
		"Толстой Лев",
		"application/fb2+zip",
		"/opds/download/zip/",
		"/opds/covers/",
		"http://opds-spec.org/acquisition",
	} {
		if !strings.Contains(news, want) {
			t.Errorf("new feed missing %q in:\n%s", want, news[:min(len(news), 800)])
		}
	}
	if strings.Contains(news, "application/x-fictionbook+xml") {
		t.Error("OPDS FB2 entry should only offer .fb2.zip, not raw .fb2")
	}

	// Жанры и книги жанра
	genresFeed := get("/opds/genres")
	if !strings.Contains(genresFeed, "Классическая проза") || !strings.Contains(genresFeed, "/opds/genre/prose_classic") {
		t.Errorf("genres feed: %s", genresFeed[:min(len(genresFeed), 500)])
	}
	genreFeed := get("/opds/genre/prose_classic")
	if !strings.Contains(genreFeed, "Война и мир") {
		t.Error("genre feed missing book")
	}

	// Поиск
	searchFeed := get("/opds/search?q=толстой")
	if !strings.Contains(searchFeed, "Война и мир") {
		t.Error("search feed missing book")
	}

	// Скачивание с Basic-аутентификацией (как делают читалки)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/Images/fb2/"+itoa64(up["results"][0].BookID), nil)
	req.SetBasicAuth("admin", "secret123")
	resp, err := plain.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("basic-auth download -> %d", resp.StatusCode)
	}

	// OpenSearch
	osd := get("/opds/opensearch")
	if !strings.Contains(osd, "{searchTerms}") {
		t.Error("opensearch descriptor broken")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestOpdsAuthorsSeriesAndToggle(t *testing.T) {
	ts, client, _ := newManageServer(t)

	resp := uploadFiles(t, client, ts.URL+"/admin/books/upload", map[string][]byte{
		"voyna.fb2": []byte(opdsFB2),
	}, nil)
	resp.Body.Close()

	get := func(path string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Accept-Language", "ru")
		req.SetBasicAuth("admin", "secret123")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// Root lists author/series navigation
	_, root := get("/opds")
	for _, want := range []string{"По авторам", "По сериям", "/opds/authors", "/opds/series"} {
		if !strings.Contains(root, want) {
			t.Errorf("root feed missing %q", want)
		}
	}

	// Author letter "Т" (opdsFB2 author last name starts with Т — Толстой)
	code, letterFeed := get("/opds/authors/" + url.PathEscape("Т"))
	if code != 200 || !strings.Contains(letterFeed, "/opds/author/") {
		t.Fatalf("authors letter -> %d, body has author link: %v", code, strings.Contains(letterFeed, "/opds/author/"))
	}
	m := regexp.MustCompile(`/opds/author/(\d+)`).FindStringSubmatch(letterFeed)
	if m == nil {
		t.Fatal("no author id in letter feed")
	}
	_, authorBooks := get("/opds/author/" + m[1])
	if !strings.Contains(authorBooks, "opds-spec.org/acquisition") {
		t.Error("author feed has no acquisition links")
	}

	// Letters are valid OPDS navigation
	if code, _ := get("/opds/series"); code != 200 {
		t.Errorf("series letters -> %d", code)
	}

	// Toggle off -> 404, on -> 200 (client is an authed admin session)
	postJSON(t, client, ts.URL+"/admin/settings", map[string]any{"opdsEnabled": false}).Body.Close()
	if code, _ := get("/opds"); code != 404 {
		t.Errorf("opds after disable -> %d, want 404", code)
	}
	postJSON(t, client, ts.URL+"/admin/settings", map[string]any{"opdsEnabled": true}).Body.Close()
	if code, _ := get("/opds"); code != 200 {
		t.Errorf("opds after enable -> %d, want 200", code)
	}
}

// 1x1 valid PNG (base64) for embedded FB2 cover testing.
const testCoverPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

const opdsRichFB2 = `<?xml version="1.0" encoding="UTF-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0" xmlns:l="http://www.w3.org/1999/xlink">
<description>
  <title-info>
    <genre>prose_classic</genre>
    <author><first-name>Лев</first-name><last-name>Толстой</last-name></author>
    <book-title>Война и мир</book-title>
    <annotation><p>Роман-эпопея о судьбах России в эпоху наполеоновских войн.</p><p>Классика мировой литературы.</p></annotation>
    <coverpage><image l:href="#cover.png"/></coverpage>
    <lang>ru</lang>
  </title-info>
  <publish-info>
    <publisher>Эксмо</publisher>
    <year>1869</year>
    <isbn>978-5-04-000001-1</isbn>
  </publish-info>
</description>
<body><section><p>Текст.</p></section></body>
<binary id="cover.png" content-type="image/png">` + testCoverPNGBase64 + `</binary>
</FictionBook>`

func TestOpdsBookInfoCoverAnnotationAndCustomShelves(t *testing.T) {
	ts, client, _ := newManageServer(t)

	// Upload a rich FB2 with cover, annotation, publisher, year, ISBN, and genre.
	resp := uploadFiles(t, client, ts.URL+"/admin/books/upload", map[string][]byte{
		"voyna.fb2": []byte(opdsRichFB2),
	}, nil)
	var up map[string][]uploadResult
	if err := json.NewDecoder(resp.Body).Decode(&up); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	bookID := up["results"][0].BookID

	// Create a custom book shelf ("Избранное 2026") and add the book + wishlist.
	resp = postJSON(t, client, ts.URL+"/api/v1/lists", map[string]any{"name": "Избранное 2026"})
	var created struct {
		List struct {
			ID int64 `json:"id"`
		} `json:"list"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	listID := created.List.ID
	postJSON(t, client, ts.URL+"/api/v1/lists/"+itoa64(listID)+"/books", map[string]any{"bookId": bookID}).Body.Close()
	postJSON(t, client, ts.URL+"/api/v1/books/"+itoa64(bookID)+"/wishlist", map[string]any{"add": true}).Body.Close()

	// Create a second user to verify list ownership isolation in OPDS.
	postJSON(t, client, ts.URL+"/admin/users", map[string]any{
		"login": "reader2", "password": "password123", "role": "user",
	}).Body.Close()

	// Import a custom collection matching the uploaded book.
	colJSON := `{"title":"Русская классика","description":"Главные романы","items":[{"title":"Война и мир","author":"Толстой Лев"}]}`
	colReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/admin/collections/import", strings.NewReader(colJSON))
	colReq.Header.Set("Content-Type", "application/json")
	colResp, err := client.Do(colReq)
	if err != nil {
		t.Fatal(err)
	}
	var colOut struct {
		Slug string `json:"slug"`
	}
	if err := json.NewDecoder(colResp.Body).Decode(&colOut); err != nil {
		t.Fatal(err)
	}
	colResp.Body.Close()
	if colOut.Slug == "" {
		t.Fatal("collection import did not return slug")
	}

	plain := &http.Client{}
	getAs := func(user, pass, path string) (int, string, http.Header) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Accept-Language", "ru")
		req.SetBasicAuth(user, pass)
		r, err := plain.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b), r.Header
	}

	// 1. Rich book info (annotation, publisher, language, issued, ISBN, genre category, cover links).
	code, news, _ := getAs("admin", "secret123", "/opds/new")
	if code != 200 {
		t.Fatalf("GET /opds/new -> %d", code)
	}
	for _, want := range []string{
		`xmlns:dc="http://purl.org/dc/terms/"`,
		"<dc:language>ru</dc:language>",
		"<dc:publisher>Эксмо</dc:publisher>",
		"<dc:issued>1869</dc:issued>",
		"<dc:identifier>urn:isbn:978-5-04-000001-1</dc:identifier>",
		`term="prose_classic"`,
		`label="Классическая проза"`,
		`<summary type="text">`,
		`<content type="html">`,
		"Роман-эпопея о судьбах России в эпоху наполеоновских войн.",
		"Классика мировой литературы.",
		`rel="http://opds-spec.org/image"`,
		`rel="http://opds-spec.org/image/thumbnail"`,
		"/opds/covers/" + itoa64(bookID),
		"/opds/download/zip/" + itoa64(bookID),
	} {
		if !strings.Contains(news, want) {
			t.Errorf("/opds/new missing %q in:\n%s", want, news)
		}
	}

	// Cover fetch via /opds/covers/{id} with Basic Auth returns valid raster image with Content-Length.
	code, _, hdr := getAs("admin", "secret123", "/opds/covers/"+itoa64(bookID))
	if code != 200 || hdr.Get("Content-Type") != "image/png" || hdr.Get("Content-Length") == "" {
		t.Errorf("opds cover fetch -> %d ct=%q cl=%q", code, hdr.Get("Content-Type"), hdr.Get("Content-Length"))
	}
	// Download via /opds/download/zip/{id} with Basic Auth returns valid zip.
	code, _, hdr = getAs("admin", "secret123", "/opds/download/zip/"+itoa64(bookID))
	if code != 200 || hdr.Get("Content-Type") != "application/zip" {
		t.Errorf("opds zip download -> %d ct=%q", code, hdr.Get("Content-Type"))
	}

	// 2. Root feed advertises both custom user shelves (/opds/lists) and collections (/opds/collections).
	code, root, _ := getAs("admin", "secret123", "/opds")
	if code != 200 {
		t.Fatalf("GET /opds -> %d", code)
	}
	for _, want := range []string{"/opds/lists", "Мои полки", "/opds/collections", "Подборки"} {
		if !strings.Contains(root, want) {
			t.Errorf("/opds root missing %q", want)
		}
	}

	// 3. User custom shelves navigation & acquisition feed.
	code, listsFeed, _ := getAs("admin", "secret123", "/opds/lists")
	if code != 200 {
		t.Fatalf("GET /opds/lists -> %d", code)
	}
	for _, want := range []string{"Избранное 2026", "Хочу прочитать", "/opds/lists/" + itoa64(listID)} {
		if !strings.Contains(listsFeed, want) {
			t.Errorf("/opds/lists missing %q in:\n%s", want, listsFeed)
		}
	}

	code, shelfBooks, _ := getAs("admin", "secret123", "/opds/lists/"+itoa64(listID))
	if code != 200 {
		t.Fatalf("GET /opds/lists/%d -> %d", listID, code)
	}
	for _, want := range []string{"Война и мир", "Роман-эпопея о судьбах России", "/opds/covers/" + itoa64(bookID)} {
		if !strings.Contains(shelfBooks, want) {
			t.Errorf("/opds/lists/%d missing %q", listID, want)
		}
	}

	// Another user must NOT be able to read admin's private shelf.
	if code, _, _ := getAs("reader2", "password123", "/opds/lists/"+itoa64(listID)); code != 404 {
		t.Errorf("other user reading admin shelf -> %d, want 404", code)
	}

	// 4. Collections navigation & acquisition feed.
	code, colsFeed, _ := getAs("admin", "secret123", "/opds/collections")
	if code != 200 {
		t.Fatalf("GET /opds/collections -> %d", code)
	}
	if !strings.Contains(colsFeed, "Русская классика") || !strings.Contains(colsFeed, "/opds/collections/"+url.PathEscape(colOut.Slug)) {
		t.Errorf("/opds/collections missing collection:\n%s", colsFeed)
	}
	code, colBooks, _ := getAs("admin", "secret123", "/opds/collections/"+url.PathEscape(colOut.Slug))
	if code != 200 {
		t.Fatalf("GET /opds/collections/%s -> %d", colOut.Slug, code)
	}
	if !strings.Contains(colBooks, "Война и мир") || !strings.Contains(colBooks, "Роман-эпопея о судьбах России") {
		t.Errorf("/opds/collections/%s missing book/annotation", colOut.Slug)
	}
}

func TestFinishedClearProgressAndDownloadFilenames(t *testing.T) {
	ts, client, _ := newManageServer(t)

	resp := uploadFiles(t, client, ts.URL+"/admin/books/upload", map[string][]byte{
		"voyna.fb2": []byte(opdsRichFB2),
	}, nil)
	var up map[string][]uploadResult
	if err := json.NewDecoder(resp.Body).Decode(&up); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	bookID := up["results"][0].BookID
	idStr := itoa64(bookID)

	// 1. Human-readable download filenames for FB2 and ZIP.
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/Images/fb2/" + idStr, "Война и мир"},
		{"/Images/zip/" + idStr, ".fb2.zip"},
	} {
		r, err := client.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		cd := r.Header.Get("Content-Disposition")
		if r.StatusCode != 200 || !strings.Contains(cd, "attachment") {
			t.Fatalf("GET %s -> %d cd=%q", tc.path, r.StatusCode, cd)
		}
		// RFC 5987 filename* carries UTF-8 percent-encoded Cyrillic; unescape to verify human-readable name.
		unescaped, _ := url.QueryUnescape(cd)
		if !strings.Contains(unescaped, tc.want) {
			t.Errorf("GET %s Content-Disposition %q missing %q", tc.path, unescaped, tc.want)
		}
	}

	// 2. Save 50% progress -> appears in /opds/reading; DELETE progress -> disappears.
	postJSON(t, client, ts.URL+"/api/v1/read/"+idStr+"/progress", map[string]any{
		"chapter": 1, "position": 0.5, "progress": 0.5,
	}).Body.Close()

	plain := &http.Client{}
	getOpds := func(path string) string {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Accept-Language", "ru")
		req.SetBasicAuth("admin", "secret123")
		r, err := plain.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != 200 {
			t.Fatalf("GET %s -> %d", path, r.StatusCode)
		}
		return string(b)
	}

	if !strings.Contains(getOpds("/opds/reading"), "Война и мир") {
		t.Fatal("book at 50% missing from /opds/reading")
	}

	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/read/"+idStr+"/progress", nil)
	delResp, err := client.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != 200 {
		t.Fatalf("DELETE progress -> %d", delResp.StatusCode)
	}
	if strings.Contains(getOpds("/opds/reading"), "Война и мир") {
		t.Fatal("book still in /opds/reading after clearing progress")
	}

	// 3. Save 97% progress -> auto-marked finished; appears in /opds/finished and Home finished shelf, excluded from /opds/reading.
	postJSON(t, client, ts.URL+"/api/v1/read/"+idStr+"/progress", map[string]any{
		"chapter": 5, "position": 0.97, "progress": 0.97,
	}).Body.Close()

	if strings.Contains(getOpds("/opds/reading"), "Война и мир") {
		t.Error("finished book (97%) must not appear in /opds/reading")
	}
	if !strings.Contains(getOpds("/opds/finished"), "Война и мир") {
		t.Error("finished book (97%) missing from /opds/finished")
	}
	if !strings.Contains(getOpds("/opds"), "/opds/finished") {
		t.Error("/opds root missing /opds/finished")
	}

	// Home shelves include "finished" shelf.
	homeResp, err := client.Get(ts.URL + "/main/getBooks/getHomeShelves")
	if err != nil {
		t.Fatal(err)
	}
	homeBody, _ := io.ReadAll(homeResp.Body)
	homeResp.Body.Close()
	if !strings.Contains(string(homeBody), `"id":"finished"`) {
		t.Errorf("home shelves missing finished shelf: %s", string(homeBody))
	}

	// Manual toggle off -> leaves /opds/finished; toggle on -> returns.
	postJSON(t, client, ts.URL+"/api/v1/books/"+idStr+"/finished", map[string]any{"finished": false}).Body.Close()
	if strings.Contains(getOpds("/opds/finished"), "Война и мир") {
		t.Error("unmarked book still in /opds/finished")
	}
	postJSON(t, client, ts.URL+"/api/v1/books/"+idStr+"/finished", map[string]any{"finished": true}).Body.Close()
	if !strings.Contains(getOpds("/opds/finished"), "Война и мир") {
		t.Error("manually marked book missing from /opds/finished")
	}
}
