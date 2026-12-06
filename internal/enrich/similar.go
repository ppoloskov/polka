package enrich

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	SourceFantLab   = "fantlab"
	SourceTasteDive = "tastedive"
	similarLimit    = 10
)

type SimilarBook struct {
	Title  string `json:"title"`
	Author string `json:"author,omitempty"`
	Source string `json:"source"`
}

type SimilarConfig struct {
	FantLab      bool
	TasteDive    bool
	TasteDiveKey string
}

type similarEntry struct {
	Results   []SimilarBook `json:"results"`
	FetchedAt time.Time     `json:"fetchedAt"`
}

type ISBNInfo struct {
	Title  string
	Author string
}

func (p *Provider) Similar(ctx context.Context, key, title, author string, cfg SimilarConfig) []SimilarBook {
	if e, ok := p.similar.Get(key); ok && time.Since(e.FetchedAt) < successTTL {
		return e.Results
	}
	var out []SimilarBook
	transient := false
	if cfg.FantLab {
		if res, err := p.fantlabSimilar(ctx, title, author); err != nil {
			transient = true
		} else {
			out = append(out, res...)
		}
	}
	if cfg.TasteDive && cfg.TasteDiveKey != "" {
		if res, err := p.tastediveSimilar(ctx, title, author, cfg.TasteDiveKey); err != nil {
			transient = true
		} else {
			out = append(out, res...)
		}
	}
	if transient && len(out) == 0 {
		return out
	}
	p.similar.Add(key, similarEntry{Results: out, FetchedAt: time.Now()})
	p.persistSimilarCache()
	return out
}

func (p *Provider) similarCachePath() string { return p.cachePath + ".similar" }

func (p *Provider) loadSimilarCache() {
	data, err := os.ReadFile(p.similarCachePath())
	if err != nil {
		return
	}
	var m map[string]similarEntry
	if json.Unmarshal(data, &m) == nil {
		for k, v := range m {
			p.similar.Add(k, v)
		}
	}
}

func (p *Provider) persistSimilarCache() {
	if p.cachePath == "" {
		return
	}
	m := make(map[string]similarEntry, p.similar.Len())
	for _, k := range p.similar.Keys() {
		if v, ok := p.similar.Peek(k); ok {
			m[k] = v
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	tmp := p.similarCachePath() + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, p.similarCachePath())
	}
}

func (p *Provider) fantlabSimilar(ctx context.Context, title, author string) ([]SimilarBook, error) {
	body, err := p.get(ctx, p.FantLabBase+"/search-works?q="+url.QueryEscape(title), false)
	if err != nil {
		return nil, err
	}
	var search struct {
		Matches []struct {
			WorkID   json.Number `json:"work_id"`
			AutorRus string      `json:"autor_rusname"`
			AllRus   string      `json:"all_autor_rusname"`
		} `json:"matches"`
	}
	if err := json.Unmarshal(body, &search); err != nil || len(search.Matches) == 0 {
		return nil, err
	}
	pick := search.Matches[0]
	if fields := strings.Fields(author); len(fields) > 0 {
		last := strings.ToLower(fields[0])
		for _, m := range search.Matches {
			if strings.Contains(strings.ToLower(m.AllRus+m.AutorRus), last) {
				pick = m
				break
			}
		}
	}
	wid := pick.WorkID.String()
	if wid == "" || wid == "0" {
		return nil, nil
	}
	body, err = p.get(ctx, p.FantLabBase+"/work/"+url.PathEscape(wid)+"/similars", false)
	if err != nil {
		return nil, err
	}
	var raw []map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	var out []SimilarBook
	for _, item := range raw {
		name, _ := item["rusname"].(string)
		if name == "" {
			name, _ = item["name"].(string)
		}
		if name == "" {
			continue
		}
		var authorName string
		if creators, ok := item["creators"].(map[string]any); ok {
			if authors, ok := creators["authors"].([]any); ok && len(authors) > 0 {
				if a, ok := authors[0].(map[string]any); ok {
					authorName, _ = a["name"].(string)
				}
			}
		}
		out = append(out, SimilarBook{Title: name, Author: authorName, Source: SourceFantLab})
		if len(out) >= similarLimit {
			break
		}
	}
	return out, nil
}

func (p *Provider) ResolveISBN(ctx context.Context, isbn string) (*ISBNInfo, error) {
	if cached, ok := p.isbn.Get(isbn); ok {
		return cached, nil
	}
	info, err := p.isbnOpenLibrary(ctx, isbn)
	if err != nil || info == nil {
		info, err = p.isbnGoogle(ctx, isbn)
	}
	if err == nil && info != nil {
		p.isbn.Add(isbn, info)
	}
	return info, err
}

func (p *Provider) isbnOpenLibrary(ctx context.Context, isbn string) (*ISBNInfo, error) {
	body, err := p.get(ctx, p.OpenLibraryBase+"/search.json?fields=title,author_name&limit=1&isbn="+url.QueryEscape(isbn), false)
	if err != nil {
		return nil, err
	}
	var data struct {
		Docs []struct {
			Title      string   `json:"title"`
			AuthorName []string `json:"author_name"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(body, &data); err != nil || len(data.Docs) == 0 || data.Docs[0].Title == "" {
		return nil, fmt.Errorf("not found")
	}
	info := &ISBNInfo{Title: data.Docs[0].Title}
	if len(data.Docs[0].AuthorName) > 0 {
		info.Author = data.Docs[0].AuthorName[0]
	}
	return info, nil
}

func (p *Provider) isbnGoogle(ctx context.Context, isbn string) (*ISBNInfo, error) {
	body, err := p.get(ctx, p.GoogleBase+"/books/v1/volumes?maxResults=1&q="+url.QueryEscape("isbn:"+isbn), false)
	if err != nil {
		return nil, err
	}
	var data struct {
		Items []struct {
			VolumeInfo struct {
				Title   string   `json:"title"`
				Authors []string `json:"authors"`
			} `json:"volumeInfo"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &data); err != nil || len(data.Items) == 0 || data.Items[0].VolumeInfo.Title == "" {
		return nil, fmt.Errorf("not found")
	}
	info := &ISBNInfo{Title: data.Items[0].VolumeInfo.Title}
	if len(data.Items[0].VolumeInfo.Authors) > 0 {
		info.Author = data.Items[0].VolumeInfo.Authors[0]
	}
	return info, nil
}

func (p *Provider) tastediveSimilar(ctx context.Context, title, author, apiKey string) ([]SimilarBook, error) {
	q := strings.TrimSpace(title + " " + author)
	u := fmt.Sprintf("%s/api/similar?type=book&limit=%d&k=%s&q=%s",
		p.TasteDiveBase, similarLimit, url.QueryEscape(apiKey), url.QueryEscape("book:"+q))
	body, err := p.get(ctx, u, false)
	if err != nil {
		return nil, err
	}
	var data struct {
		Similar struct {
			Results []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"results"`
		} `json:"similar"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	var out []SimilarBook
	for _, r := range data.Similar.Results {
		if r.Type == "book" && r.Name != "" {
			out = append(out, SimilarBook{Title: r.Name, Source: SourceTasteDive})
		}
	}
	return out, nil
}
