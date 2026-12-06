// Package enrich enriches books with external ratings, covers, and similar books:
// LiveLib, Google Books, Open Library, FantLab, TasteDive. Results are LRU-cached.
package enrich

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/hashicorp/golang-lru/v2/expirable"
)

const (
	SourceLiveLib     = "livelib"
	SourceGoogleBooks = "google_books"
	SourceOpenLibrary = "open_library"

	successTTL   = 30 * 24 * time.Hour
	negativeTTL  = 7 * 24 * time.Hour
	transientTTL = 5 * time.Minute
	httpTimeout  = 6 * time.Second
	maxCacheSize = 4096
)

var Sources = []string{SourceLiveLib, SourceGoogleBooks, SourceOpenLibrary}

type Result struct {
	Source       string  `json:"source"`
	Rating       float64 `json:"rating"`
	RatingsCount int     `json:"ratingsCount,omitempty"`
	InfoURL      string  `json:"infoUrl,omitempty"`
	CoverURL     string  `json:"coverUrl,omitempty"`
}

type Enrichment struct {
	Primary          *Result  `json:"primary"`
	Sources          []Result `json:"sources"`
	Negative         bool     `json:"negative"`
	ExtraSourceCount int      `json:"extraSourceCount"`
	CoverURL         string   `json:"coverUrl,omitempty"`
}

type cacheEntry struct {
	Result    *Enrichment `json:"result"`
	FetchedAt time.Time   `json:"fetchedAt"`
}

type Provider struct {
	client    *http.Client
	cachePath string

	mu      sync.Mutex
	saveMu  sync.Mutex
	cache   *lru.Cache[string, cacheEntry]
	similar *lru.Cache[string, similarEntry]
	isbn    *expirable.LRU[string, *ISBNInfo]
	backoff map[string]time.Time

	LiveLibBase     string
	GoogleBase      string
	OpenLibraryBase string
	FantLabBase     string
	TasteDiveBase   string
}

func New(cachePath string) *Provider {
	c, _ := lru.New[string, cacheEntry](maxCacheSize)
	sim, _ := lru.New[string, similarEntry](maxCacheSize)
	p := &Provider{
		client: &http.Client{
			Timeout: httpTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("too many redirects")
				}
				return nil
			},
		},
		cachePath:       cachePath,
		cache:           c,
		similar:         sim,
		isbn:            expirable.NewLRU[string, *ISBNInfo](1024, nil, 24*time.Hour),
		backoff:         map[string]time.Time{},
		LiveLibBase:     "https://www.livelib.ru",
		GoogleBase:      "https://www.googleapis.com",
		OpenLibraryBase: "https://openlibrary.org",
		FantLabBase:     "https://api.fantlab.ru",
		TasteDiveBase:   "https://tastedive.com",
	}
	p.loadCache()
	p.loadSimilarCache()
	return p
}

// Clear resets in-memory caches (used after catalog replacement).
func (p *Provider) Clear() {
	if p == nil {
		return
	}
	p.cache.Purge()
	p.similar.Purge()
}

func safeHTTPURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

func (p *Provider) loadCache() {
	data, err := os.ReadFile(p.cachePath)
	if err != nil {
		return
	}
	var m map[string]cacheEntry
	if json.Unmarshal(data, &m) == nil {
		for k, v := range m {
			p.cache.Add(k, v)
		}
	}
}

func (p *Provider) persistCache() {
	if p.cachePath == "" {
		return
	}
	m := make(map[string]cacheEntry, p.cache.Len())
	for _, k := range p.cache.Keys() {
		if v, ok := p.cache.Peek(k); ok {
			m[k] = v
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	tmp := p.cachePath + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, p.cachePath)
	}
}

func (p *Provider) Get(ctx context.Context, key, title, author string, enabled map[string]bool) *Enrichment {
	if e, ok := p.cache.Get(key); ok && e.Result != nil {
		ttl := successTTL
		if e.Result.Negative {
			ttl = negativeTTL
		}
		if time.Since(e.FetchedAt) < ttl {
			return e.Result
		}
	}

	res := &Enrichment{}
	transientOnly := true
	for _, source := range Sources {
		if !enabled[source] {
			continue
		}
		p.mu.Lock()
		wait := p.backoff[source]
		p.mu.Unlock()
		if time.Now().Before(wait) {
			continue
		}
		r, err := p.fetch(ctx, source, title, author)
		if err != nil {
			p.mu.Lock()
			p.backoff[source] = time.Now().Add(transientTTL)
			p.mu.Unlock()
			continue
		}
		transientOnly = false
		if r != nil {
			r.InfoURL = safeHTTPURL(r.InfoURL)
			r.CoverURL = safeHTTPURL(r.CoverURL)
			res.Sources = append(res.Sources, *r)
			if res.Primary == nil {
				res.Primary = r
			}
			if res.CoverURL == "" {
				res.CoverURL = r.CoverURL
			}
		}
	}

	if len(res.Sources) > 0 {
		res.ExtraSourceCount = len(res.Sources) - 1
	} else {
		res.Negative = true
		if transientOnly {
			return res
		}
	}

	p.cache.Add(key, cacheEntry{Result: res, FetchedAt: time.Now()})
	p.persistCache()
	return res
}

func (p *Provider) fetch(ctx context.Context, source, title, author string) (*Result, error) {
	switch source {
	case SourceLiveLib:
		return p.fetchLiveLib(ctx, title)
	case SourceGoogleBooks:
		return p.fetchGoogleBooks(ctx, title, author)
	case SourceOpenLibrary:
		return p.fetchOpenLibrary(ctx, title, author)
	}
	return nil, nil
}

func (p *Provider) get(ctx context.Context, rawURL string, browser bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if browser {
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Gecko/20100101 Firefox/125.0")
		req.Header.Set("Accept-Language", "ru,en;q=0.7")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", rawURL, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

var livelibRe = regexp.MustCompile(`(?s)href="(/book/\d+[^"]*)".*?itemprop="ratingValue">([\d.,]+)`)

func (p *Provider) fetchLiveLib(ctx context.Context, title string) (*Result, error) {
	body, err := p.get(ctx, p.LiveLibBase+"/find/books/"+url.PathEscape(strings.TrimSpace(title)), true)
	if err != nil {
		return nil, err
	}
	m := livelibRe.FindSubmatch(body)
	if m == nil {
		return nil, nil
	}
	rating, err := strconv.ParseFloat(strings.ReplaceAll(string(m[2]), ",", "."), 64)
	if err != nil || rating <= 0 {
		return nil, nil
	}
	return &Result{Source: SourceLiveLib, Rating: rating, InfoURL: p.LiveLibBase + string(m[1])}, nil
}

func (p *Provider) fetchGoogleBooks(ctx context.Context, title, author string) (*Result, error) {
	q := fmt.Sprintf(`intitle:%q`, title)
	if author != "" {
		q += fmt.Sprintf(` inauthor:%q`, author)
	}
	body, err := p.get(ctx, p.GoogleBase+"/books/v1/volumes?maxResults=10&q="+url.QueryEscape(q), false)
	if err != nil {
		return nil, err
	}
	var data struct {
		Items []struct {
			VolumeInfo struct {
				AverageRating float64 `json:"averageRating"`
				RatingsCount  int     `json:"ratingsCount"`
				InfoLink      string  `json:"infoLink"`
				ImageLinks    struct {
					Thumbnail string `json:"thumbnail"`
				} `json:"imageLinks"`
			} `json:"volumeInfo"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	for _, item := range data.Items {
		v := item.VolumeInfo
		if v.AverageRating <= 0 {
			continue
		}
		return &Result{
			Source: SourceGoogleBooks, Rating: v.AverageRating, RatingsCount: v.RatingsCount,
			InfoURL:  v.InfoLink,
			CoverURL: strings.Replace(v.ImageLinks.Thumbnail, "http://", "https://", 1),
		}, nil
	}
	return nil, nil
}

func (p *Provider) fetchOpenLibrary(ctx context.Context, title, author string) (*Result, error) {
	params := url.Values{"title": {title}, "limit": {"5"}, "fields": {"key,title,ratings_average,ratings_count,cover_i"}}
	if author != "" {
		params.Set("author", author)
	}
	body, err := p.get(ctx, p.OpenLibraryBase+"/search.json?"+params.Encode(), false)
	if err != nil {
		return nil, err
	}
	var data struct {
		Docs []struct {
			Key            string  `json:"key"`
			RatingsAverage float64 `json:"ratings_average"`
			RatingsCount   int     `json:"ratings_count"`
			CoverI         int     `json:"cover_i"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	for _, doc := range data.Docs {
		if doc.RatingsAverage <= 0 {
			continue
		}
		r := &Result{
			Source: SourceOpenLibrary, Rating: doc.RatingsAverage, RatingsCount: doc.RatingsCount,
			InfoURL: p.OpenLibraryBase + doc.Key,
		}
		if doc.CoverI > 0 {
			r.CoverURL = fmt.Sprintf("https://covers.openlibrary.org/b/id/%d-M.jpg", doc.CoverI)
		}
		return r, nil
	}
	return nil, nil
}
