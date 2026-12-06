// Package library — access to book files: archives (zip/7z) and folders
// inside the library root, plus cover and FB2/EPUB/TXT extraction.
package library

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/crc32"
	"html"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bodgit/sevenzip"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/vestigiumincaligne/polka/internal/ppmd8"
	"golang.org/x/sync/singleflight"
)

var ErrNoFile = errors.New("book file not found")

const (
	coverCacheSize        = 512
	metaCacheSize         = 2048
	archivePoolSize       = 32
	epubCacheSize         = 8
	maxBookBytes    int64 = 64 << 20
	maxBinaryBytes  int64 = 16 << 20
	maxDepth              = 256
)

type Library struct {
	root          string
	coverCacheDir string

	mu          sync.Mutex
	rootFS      *os.Root
	archivePool *lru.Cache[string, *cachedArchive]
	epubCache   *lru.Cache[string, []byte]
	covers      *lru.Cache[int64, coverEntry]
	metaCache   *lru.Cache[string, *FB2Meta]
	sf          singleflight.Group
	metaSF      singleflight.Group
}

type coverEntry struct {
	data []byte
	mime string
}

type archiveEntry struct {
	name string
	size int64
	open func() (io.ReadCloser, error)
}

// cachedArchive keeps an opened ZIP/7z file and an O(1) entry lookup table.
type cachedArchive struct {
	file    *os.File
	size    int64
	modTime time.Time
	byExact map[string]archiveEntry // lowercase full name -> entry
	byStem  map[string]archiveEntry // lowercase basename without ext -> entry
	sample  []string
	total   int

	mu      sync.Mutex // guards refs/evicted AND serializes 7z/zip ReaderAt opens
	refs    int
	evicted bool
}

func (a *cachedArchive) acquire() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.evicted {
		return false
	}
	a.refs++
	return true
}

func (a *cachedArchive) release() {
	a.mu.Lock()
	a.refs--
	shouldClose := a.evicted && a.refs == 0
	a.mu.Unlock()
	if shouldClose && a.file != nil {
		_ = a.file.Close()
	}
}

func (a *cachedArchive) markEvicted() {
	a.mu.Lock()
	a.evicted = true
	shouldClose := a.refs == 0
	a.mu.Unlock()
	if shouldClose && a.file != nil {
		_ = a.file.Close()
	}
}

type refReadCloser struct {
	io.ReadCloser
	arch *cachedArchive
	once sync.Once
}

func (r *refReadCloser) Close() error {
	err := r.ReadCloser.Close()
	r.once.Do(r.arch.release)
	return err
}

func New(root string) *Library {
	if root == "" {
		return nil
	}
	covers, _ := lru.New[int64, coverEntry](coverCacheSize)
	metas, _ := lru.New[string, *FB2Meta](metaCacheSize)
	epubs, _ := lru.New[string, []byte](epubCacheSize)
	pool, _ := lru.NewWithEvict[string, *cachedArchive](archivePoolSize, func(_ string, a *cachedArchive) {
		a.markEvicted()
	})
	rootFS, _ := os.OpenRoot(root)
	return &Library{root: root, rootFS: rootFS, covers: covers, metaCache: metas, epubCache: epubs, archivePool: pool}
}

// SetCoverCacheDir enables persistent on-disk caching for transcoded JXL->JPEG covers.
func (l *Library) SetCoverCacheDir(dir string) {
	if l == nil || dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err == nil {
		l.mu.Lock()
		l.coverCacheDir = dir
		l.mu.Unlock()
	}
}

// Close releases the root directory handle and all pooled archive handles.
func (l *Library) Close() error {
	if l == nil {
		return nil
	}
	if l.archivePool != nil {
		l.archivePool.Purge()
	}
	if l.epubCache != nil {
		l.epubCache.Purge()
	}
	l.mu.Lock()
	r := l.rootFS
	l.rootFS = nil
	l.mu.Unlock()
	if r != nil {
		return r.Close()
	}
	return nil
}

func (l *Library) ensureRoot() (*os.Root, error) {
	if l == nil {
		return nil, ErrNoFile
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rootFS != nil {
		return l.rootFS, nil
	}
	r, err := os.OpenRoot(l.root)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoFile, err)
	}
	l.rootFS = r
	return r, nil
}

func relPath(folder string) string {
	if folder == "" {
		return "."
	}
	return filepath.Clean(filepath.FromSlash(folder))
}

func boundedReadAll(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("entry size exceeds limit of %d bytes", max)
	}
	return data, nil
}

type Health struct {
	Root    string `json:"root"`
	Exists  bool   `json:"exists"`
	Entries int    `json:"entries"`
}

func (l *Library) Health() Health {
	if l == nil {
		return Health{}
	}
	h := Health{Root: l.root}
	entries, err := os.ReadDir(l.root)
	if err != nil {
		return h
	}
	h.Exists = true
	h.Entries = len(entries)
	return h
}

func (l *Library) HasArchive(folder string) bool {
	if l == nil || !pathInside(l.root, folder) {
		return false
	}
	rootFS, err := l.ensureRoot()
	if err != nil {
		return false
	}
	rel := relPath(folder)
	for _, ap := range archiveCandidates(rel) {
		if _, err := rootFS.Stat(ap); err == nil {
			return true
		}
	}
	return false
}

// Open returns the contents of a book file (from a subfolder or a pooled ZIP/7z archive).
func (l *Library) Open(folder, file, ext string) (io.ReadCloser, int64, error) {
	name := file + "." + ext
	if !pathInside(l.root, folder) || strings.ContainsAny(name, `/\`) {
		return nil, 0, fmt.Errorf("%w: %s/%s", ErrNoFile, folder, name)
	}
	rootFS, err := l.ensureRoot()
	if err != nil {
		return nil, 0, err
	}
	rel := relPath(folder)

	if fi, err := rootFS.Stat(rel); err == nil && fi.IsDir() {
		f, err := rootFS.Open(filepath.Join(rel, name))
		if err != nil {
			return nil, 0, fmt.Errorf("%w: %s/%s", ErrNoFile, folder, name)
		}
		fi, err := f.Stat()
		if err != nil || fi.IsDir() {
			f.Close()
			return nil, 0, fmt.Errorf("%w: %s/%s", ErrNoFile, folder, name)
		}
		if strings.EqualFold(ext, "epub") {
			return unwrapEPUB(f, fi.Size())
		}
		return f, fi.Size(), nil
	}

	var tried []string
	for _, ap := range archiveCandidates(rel) {
		rc, size, err := l.openFromArchive(rootFS, ap, name)
		if err == nil {
			if strings.EqualFold(ext, "epub") {
				return unwrapEPUB(rc, size)
			}
			return rc, size, nil
		}
		tried = append(tried, filepath.Base(ap)+": "+err.Error())
	}
	return nil, 0, fmt.Errorf("%w: %q — %s", ErrNoFile, name, strings.Join(tried, "; "))
}

// OpenForDownload opens a book for download, embedding a Flibusta sidecar
// cover into FB2 files that lack an embedded cover. When no sidecar cover
// applies it streams directly from Open without buffering.
func (l *Library) OpenForDownload(folder, file, ext string) (io.ReadCloser, int64, error) {
	rc, size, err := l.Open(folder, file, ext)
	if err != nil {
		return nil, 0, err
	}
	if !strings.EqualFold(ext, "fb2") {
		return rc, size, nil
	}
	coverData, coverMime, ok, err := l.sidecarCover(folder, file)
	if err != nil || !ok || len(coverData) == 0 {
		return rc, size, nil
	}
	coverData, coverMime, err = normalizeCover(coverData, coverMime)
	if err != nil || len(coverData) == 0 {
		return rc, size, nil
	}
	raw, err := boundedReadAll(rc, maxBookBytes)
	rc.Close()
	if err != nil {
		return nil, 0, err
	}
	out := EmbedCoverIntoFB2(raw, coverData, coverMime)
	return io.NopCloser(bytes.NewReader(out)), int64(len(out)), nil
}

// EmbedCoverIntoFB2 injects a cover image into an FB2 document when it does
// not already contain a <coverpage> element.
func EmbedCoverIntoFB2(raw, cover []byte, coverMime string) []byte {
	if len(raw) == 0 || len(cover) == 0 {
		return raw
	}
	lower := bytes.ToLower(raw)
	if bytes.Contains(lower, []byte("<coverpage")) {
		return raw
	}
	tiEnd := bytes.Index(lower, []byte("</title-info>"))
	fbEnd := bytes.LastIndex(lower, []byte("</fictionbook>"))
	if tiEnd < 0 || fbEnd < 0 || fbEnd < tiEnd {
		return raw
	}
	if coverMime == "" {
		coverMime = sniffImageMime(cover)
	}
	imgExt := "jpg"
	switch coverMime {
	case "image/png":
		imgExt = "png"
	case "image/gif":
		imgExt = "gif"
	case "image/webp":
		imgExt = "webp"
	}
	coverID := "polka-cover." + imgExt

	prefix := "l"
	fbStart := bytes.Index(lower, []byte("<fictionbook"))
	var out bytes.Buffer
	out.Grow(len(raw) + base64.StdEncoding.EncodedLen(len(cover)) + 256)
	needXlink := false
	fbTagEnd := -1
	if fbStart >= 0 {
		if relEnd := bytes.IndexByte(raw[fbStart:], '>'); relEnd > 0 {
			fbTagEnd = fbStart + relEnd
			header := lower[fbStart:fbTagEnd]
			if !bytes.Contains(header, []byte("xmlns:l=")) {
				if bytes.Contains(header, []byte("xmlns:xlink=")) {
					prefix = "xlink"
				} else {
					needXlink = true
				}
			}
		}
	}

	if needXlink && fbTagEnd > 0 {
		out.Write(raw[:fbTagEnd])
		out.WriteString(` xmlns:l="http://www.w3.org/1999/xlink"`)
		out.Write(raw[fbTagEnd:tiEnd])
	} else {
		out.Write(raw[:tiEnd])
	}
	fmt.Fprintf(&out, `<coverpage><image %s:href="#%s"/></coverpage>`, prefix, coverID)
	out.Write(raw[tiEnd:fbEnd])
	fmt.Fprintf(&out, "\n<binary id=%q content-type=%q>", coverID, coverMime)
	enc := base64.NewEncoder(base64.StdEncoding, &out)
	_, _ = enc.Write(cover)
	_ = enc.Close()
	out.WriteString("</binary>\n")
	out.Write(raw[fbEnd:])
	return out.Bytes()
}

func (l *Library) getArchive(rootFS *os.Root, rel string) (*cachedArchive, error) {
	if a, ok := l.archivePool.Get(rel); ok {
		if fi, err := rootFS.Stat(rel); err == nil && fi.Size() == a.size && fi.ModTime().Equal(a.modTime) {
			if a.acquire() {
				return a, nil
			}
		} else {
			l.archivePool.Remove(rel)
		}
	}
	f, err := rootFS.Open(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("not on disk")
		}
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		f.Close()
		return nil, fmt.Errorf("not an archive")
	}
	arch := &cachedArchive{
		file:    f,
		size:    fi.Size(),
		modTime: fi.ModTime(),
		byExact: make(map[string]archiveEntry),
		byStem:  make(map[string]archiveEntry),
	}
	addEntry := func(e archiveEntry) {
		arch.total++
		if len(arch.sample) < 5 {
			arch.sample = append(arch.sample, e.name)
		}
		low := strings.ToLower(e.name)
		arch.byExact[low] = e
		stem := strings.ToLower(strings.TrimSuffix(filepath.Base(e.name), filepath.Ext(e.name)))
		if _, exists := arch.byStem[stem]; !exists {
			arch.byStem[stem] = e
		}
	}
	if strings.EqualFold(filepath.Ext(rel), ".7z") {
		zr, err := sevenzip.NewReader(f, fi.Size())
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("not a valid 7z: %v", err)
		}
		for _, entry := range zr.File {
			e := entry
			addEntry(archiveEntry{name: e.Name, size: int64(e.UncompressedSize), open: e.Open})
		}
	} else {
		zr, err := zip.NewReader(f, fi.Size())
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("not a valid zip: %v", err)
		}
		for _, entry := range zr.File {
			e := entry
			addEntry(archiveEntry{name: e.Name, size: int64(e.UncompressedSize64), open: func() (io.ReadCloser, error) {
				return openZipEntry(e)
			}})
		}
	}
	arch.refs = 1
	l.archivePool.Add(rel, arch)
	return arch, nil
}

const zipMethodPPMd = 98

func openZipEntry(e *zip.File) (io.ReadCloser, error) {
	if e.Method != zipMethodPPMd {
		return e.Open()
	}
	if e.UncompressedSize64 > uint64(maxBookBytes) {
		return nil, fmt.Errorf("ppmd entry %q exceeds %d bytes", e.Name, maxBookBytes)
	}
	rc, err := e.OpenRaw()
	if err != nil {
		return nil, err
	}
	raw, err := boundedReadAll(rc, maxBookBytes)
	if err != nil {
		return nil, err
	}
	data, err := ppmd8.Decode(raw, int64(e.UncompressedSize64))
	if err != nil {
		return nil, err
	}
	if e.CRC32 != 0 && crc32.ChecksumIEEE(data) != e.CRC32 {
		return nil, fmt.Errorf("ppmd entry %q: CRC32 mismatch", e.Name)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (l *Library) openFromArchive(rootFS *os.Root, rel, name string) (io.ReadCloser, int64, error) {
	arch, err := l.getArchive(rootFS, rel)
	if err != nil {
		return nil, 0, err
	}
	entry, ok := arch.byExact[strings.ToLower(name)]
	if !ok {
		entry, ok = arch.byExact[strings.ToLower(entryStem(name))]
	}
	if !ok {
		arch.release()
		return nil, 0, fmt.Errorf("entry %q not found among %d entries (e.g. %s)", name, arch.total, strings.Join(arch.sample, ", "))
	}
	rc, err := entry.open()
	if err != nil {
		arch.release()
		return nil, 0, err
	}
	return &refReadCloser{ReadCloser: rc, arch: arch}, entry.size, nil
}

type multiReadCloser struct {
	io.Reader
	io.Closer
}

func unwrapEPUB(rc io.ReadCloser, size int64) (io.ReadCloser, int64, error) {
	var magic [6]byte
	n, err := io.ReadFull(rc, magic[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		rc.Close()
		return nil, 0, err
	}
	prefix := magic[:n]
	if bytes.Equal(prefix, []byte{0x37, 0x7A, 0xBC, 0xAF, 0x27, 0x1C}) {
		rest, err := boundedReadAll(rc, maxBookBytes-int64(len(prefix)))
		rc.Close()
		if err != nil {
			return nil, 0, err
		}
		data := append(append(make([]byte, 0, len(prefix)+len(rest)), prefix...), rest...)
		repacked, err := sevenZToEpub(data)
		if err != nil {
			return nil, 0, fmt.Errorf("unwrap epub 7z: %w", err)
		}
		return io.NopCloser(bytes.NewReader(repacked)), int64(len(repacked)), nil
	}
	return &multiReadCloser{Reader: io.MultiReader(bytes.NewReader(prefix), rc), Closer: rc}, size, nil
}

func isSafeArchivePath(name string) bool {
	if name == "" {
		return false
	}
	norm := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(norm, "/") || path.IsAbs(norm) {
		return false
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return false
		}
	}
	clean := path.Clean(norm)
	return clean != ".." && !strings.HasPrefix(clean, "../")
}

func sevenZToEpub(data []byte) ([]byte, error) {
	zr, err := sevenzip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	prefix, prefixSet := "", false
	for _, e := range zr.File {
		if i := strings.IndexByte(e.Name, '/'); i >= 0 {
			p := e.Name[:i+1]
			if !prefixSet {
				prefix, prefixSet = p, true
			} else if p != prefix {
				prefix = ""
				break
			}
		}
	}
	type entry struct {
		name string
		data []byte
	}
	var entries []entry
	var totalBytes int64
	for _, e := range zr.File {
		if prefix != "" && !strings.HasPrefix(e.Name, prefix) {
			continue
		}
		name := strings.TrimPrefix(e.Name, prefix)
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if !isSafeArchivePath(e.Name) || !isSafeArchivePath(name) {
			return nil, fmt.Errorf("unsafe archive entry path %q", e.Name)
		}
		erc, err := e.Open()
		if err != nil {
			return nil, err
		}
		b, err := boundedReadAll(erc, maxBookBytes-totalBytes)
		erc.Close()
		if err != nil {
			return nil, err
		}
		totalBytes += int64(len(b))
		entries = append(entries, entry{name, b})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].name == "mimetype" && entries[j].name != "mimetype"
	})
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.name == "mimetype" {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(e.data); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func archiveCandidates(p string) []string {
	out := []string{p}
	base := p
	if e := strings.ToLower(filepath.Ext(p)); e == ".zip" || e == ".7z" {
		base = strings.TrimSuffix(p, filepath.Ext(p))
	}
	for _, e := range []string{".7z", ".zip"} {
		if c := base + e; c != p {
			out = append(out, c)
		}
	}
	return out
}

func entryStem(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) }

func entryNotFound(want string, names []string) error {
	sample := names
	if len(sample) > 5 {
		sample = sample[:5]
	}
	return fmt.Errorf("entry %q not found among %d entries (e.g. %s)", want, len(names), strings.Join(sample, ", "))
}

func pathInside(root, rel string) bool {
	full := filepath.Join(root, filepath.FromSlash(rel))
	r, err := filepath.Rel(root, full)
	if err != nil {
		return false
	}
	return r == "." || (!strings.HasPrefix(r, ".."+string(os.PathSeparator)) && r != "..")
}

// --- Covers (LRU + singleflight + optional disk JXL cache) ---

func (l *Library) Cover(bookID int64, folder, file, ext string) ([]byte, string, error) {
	if l == nil {
		return nil, "", ErrNoFile
	}
	if c, ok := l.covers.Get(bookID); ok {
		if c.data == nil {
			return nil, "", ErrNoFile
		}
		return c.data, c.mime, nil
	}
	v, err, _ := l.sf.Do(strconv.FormatInt(bookID, 10), func() (any, error) {
		if c, ok := l.covers.Get(bookID); ok {
			return c, nil
		}
		if d := l.readDiskCover(bookID); len(d) > 0 {
			entry := coverEntry{data: d, mime: "image/jpeg"}
			l.covers.Add(bookID, entry)
			return entry, nil
		}
		data, mime, wasJXL, err := l.extractCover(folder, file, ext)
		if err != nil {
			if errors.Is(err, ErrNoFile) {
				l.covers.Add(bookID, coverEntry{})
			}
			return coverEntry{}, err
		}
		if wasJXL && mime == "image/jpeg" {
			l.writeDiskCover(bookID, data)
		}
		entry := coverEntry{data: data, mime: mime}
		l.covers.Add(bookID, entry)
		return entry, nil
	})
	if err != nil {
		return nil, "", err
	}
	c := v.(coverEntry)
	if c.data == nil {
		return nil, "", ErrNoFile
	}
	return c.data, c.mime, nil
}

func (l *Library) readDiskCover(bookID int64) []byte {
	l.mu.Lock()
	dir := l.coverCacheDir
	l.mu.Unlock()
	if dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, strconv.FormatInt(bookID, 10)+".jpg"))
	if err != nil {
		return nil
	}
	return data
}

func (l *Library) writeDiskCover(bookID int64, data []byte) {
	l.mu.Lock()
	dir := l.coverCacheDir
	l.mu.Unlock()
	if dir == "" {
		return
	}
	dst := filepath.Join(dir, strconv.FormatInt(bookID, 10)+".jpg")
	tmp := dst + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, dst)
	}
}

func (l *Library) ResetCovers() {
	if l == nil {
		return
	}
	if l.covers != nil {
		l.covers.Purge()
	}
	if l.metaCache != nil {
		l.metaCache.Purge()
	}
	if l.epubCache != nil {
		l.epubCache.Purge()
	}
	l.mu.Lock()
	dir := l.coverCacheDir
	l.mu.Unlock()
	if dir != "" {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
}

func (l *Library) sidecarCover(folder, file string) ([]byte, string, bool, error) {
	base := strings.TrimSuffix(filepath.Base(folder), filepath.Ext(folder))
	if base == "" || base == "." || base == ".." {
		return nil, "", false, nil
	}
	rootFS, err := l.ensureRoot()
	if err != nil {
		return nil, "", false, err
	}
	stem := strings.ToLower(file)
	for _, aext := range []string{".zip", ".7z"} {
		arch, err := l.getArchive(rootFS, filepath.Join("covers", base+aext))
		if err != nil {
			continue
		}
		entry, ok := arch.byStem[stem]
		if !ok {
			arch.release()
			continue
		}
		rc, err := entry.open()
		if err != nil {
			arch.release()
			return nil, "", false, err
		}
		data, err := boundedReadAll(rc, maxBinaryBytes)
		rc.Close()
		arch.release()
		if err != nil || len(data) == 0 {
			return nil, "", false, err
		}
		mime := coverImageMime[strings.ToLower(filepath.Ext(entry.name))]
		if mime == "" {
			mime = sniffImageMime(data)
		}
		return data, mime, true, nil
	}
	return nil, "", false, nil
}

func sniffImageMime(d []byte) string {
	switch {
	case len(d) >= 3 && d[0] == 0xFF && d[1] == 0xD8 && d[2] == 0xFF:
		return "image/jpeg"
	case len(d) >= 8 && string(d[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(d) >= 6 && (string(d[:6]) == "GIF87a" || string(d[:6]) == "GIF89a"):
		return "image/gif"
	case len(d) >= 12 && string(d[:4]) == "RIFF" && string(d[8:12]) == "WEBP":
		return "image/webp"
	case IsJXL(d):
		return "image/jxl"
	}
	return "image/jpeg"
}

var coverImageMime = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png",
	".gif": "image/gif", ".webp": "image/webp", ".jxl": "image/jxl",
}

func (l *Library) extractCover(folder, file, ext string) ([]byte, string, bool, error) {
	if data, mime, ok, err := l.sidecarCover(folder, file); err != nil {
		return nil, "", false, err
	} else if ok {
		wasJXL := IsJXL(data) || strings.EqualFold(mime, "image/jxl")
		d, m, err := normalizeCover(data, mime)
		return d, m, wasJXL, err
	}
	switch strings.ToLower(ext) {
	case "fb2":
		rc, _, err := l.Open(folder, file, ext)
		if err != nil {
			return nil, "", false, err
		}
		defer rc.Close()
		meta, err := ParseFB2(io.LimitReader(rc, maxBookBytes), true)
		if err != nil {
			return nil, "", false, err
		}
		if len(meta.Cover) == 0 {
			return nil, "", false, ErrNoFile
		}
		wasJXL := IsJXL(meta.Cover) || strings.EqualFold(meta.CoverMime, "image/jxl")
		d, m, err := normalizeCover(meta.Cover, meta.CoverMime)
		return d, m, wasJXL, err
	case "epub":
		raw, err := l.readEPUBBytes(folder, file, ext)
		if err != nil {
			return nil, "", false, err
		}
		data, mime, err := EPUBCover(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return nil, "", false, err
		}
		wasJXL := IsJXL(data) || strings.EqualFold(mime, "image/jxl")
		d, m, err := normalizeCover(data, mime)
		return d, m, wasJXL, err
	}
	return nil, "", false, ErrNoFile
}

// readEPUBBytes caches decompressed EPUB bytes in a small LRU so reading
// chapters and 40+ illustrations only unpacks the EPUB archive once.
func (l *Library) readEPUBBytes(folder, file, ext string) ([]byte, error) {
	key := folder + "\x00" + file
	if raw, ok := l.epubCache.Get(key); ok {
		return raw, nil
	}
	rc, _, err := l.Open(folder, file, ext)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := boundedReadAll(rc, maxBookBytes)
	if err != nil {
		return nil, err
	}
	if _, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err == nil {
		l.epubCache.Add(key, raw)
	}
	return raw, nil
}

func (l *Library) Text(folder, file, ext string, imgURL func(string) string) (*FB2Text, error) {
	switch strings.ToLower(ext) {
	case "fb2":
		rc, _, err := l.Open(folder, file, ext)
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return ParseFB2Text(rc, imgURL)
	case "txt":
		rc, _, err := l.Open(folder, file, ext)
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return ParseTXT(rc)
	case "epub":
		raw, err := l.readEPUBBytes(folder, file, ext)
		if err != nil {
			return nil, err
		}
		return EPUBText(bytes.NewReader(raw), int64(len(raw)), imgURL)
	}
	return nil, ErrNoFile
}

func (l *Library) Binary(folder, file, ext, id string) ([]byte, string, error) {
	switch strings.ToLower(ext) {
	case "fb2":
		rc, _, err := l.Open(folder, file, ext)
		if err != nil {
			return nil, "", err
		}
		defer rc.Close()
		data, mime, err := ExtractBinary(io.LimitReader(rc, maxBookBytes), id)
		if err != nil {
			return nil, "", err
		}
		return normalizeCover(data, mime)
	case "epub":
		raw, err := l.readEPUBBytes(folder, file, ext)
		if err != nil {
			return nil, "", err
		}
		data, mime, err := EPUBBinary(bytes.NewReader(raw), int64(len(raw)), id)
		if err != nil {
			return nil, "", err
		}
		return normalizeCover(data, mime)
	}
	return nil, "", ErrNoFile
}

func (l *Library) Meta(folder, file, ext string) (*FB2Meta, error) {
	if l == nil {
		return nil, ErrNoFile
	}
	lowExt := strings.ToLower(ext)
	if lowExt != "fb2" && lowExt != "epub" {
		return nil, ErrNoFile
	}
	key := folder + "\x00" + file + "\x00" + lowExt
	if l.metaCache != nil {
		if m, ok := l.metaCache.Get(key); ok {
			if m == nil {
				return nil, ErrNoFile
			}
			return m, nil
		}
	}
	v, err, _ := l.metaSF.Do(key, func() (any, error) {
		if l.metaCache != nil {
			if m, ok := l.metaCache.Get(key); ok {
				if m == nil {
					return nil, ErrNoFile
				}
				return m, nil
			}
		}
		var m *FB2Meta
		var err error
		switch lowExt {
		case "fb2":
			rc, _, oerr := l.Open(folder, file, ext)
			if oerr != nil {
				err = oerr
			} else {
				m, err = ParseFB2(rc, false)
				rc.Close()
			}
		case "epub":
			raw, oerr := l.readEPUBBytes(folder, file, ext)
			if oerr != nil {
				err = oerr
			} else if em, perr := ParseEPUBMeta(bytes.NewReader(raw), int64(len(raw))); perr != nil {
				err = perr
			} else {
				m = &FB2Meta{
					Title:     em.Title,
					Lang:      em.Language,
					Publisher: em.Publisher,
				}
				if len(em.Date) >= 4 {
					m.Year = em.Date[:4]
				}
				if em.Description != "" {
					var sb strings.Builder
					for _, p := range strings.Split(em.Description, "\n") {
						if p = strings.TrimSpace(p); p != "" {
							sb.WriteString("<p>")
							sb.WriteString(html.EscapeString(p))
							sb.WriteString("</p>")
						}
					}
					m.AnnotationHTML = sb.String()
				}
			}
		}
		if err != nil {
			if errors.Is(err, ErrNoFile) && l.metaCache != nil {
				l.metaCache.Add(key, nil)
			}
			return nil, err
		}
		if l.metaCache != nil {
			l.metaCache.Add(key, m)
		}
		return m, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*FB2Meta), nil
}
