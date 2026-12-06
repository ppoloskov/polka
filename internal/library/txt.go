package library

import (
	"fmt"
	"html"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

var txtMaxSize int64 = 32 << 20 // protective size cap (var so tests can override)

const txtChapterChars = 40_000 // approximate "chapter" size in characters

// ParseTXT turns a plain-text file into chapters for the reader.
// Non-UTF-8 files are assumed to be windows-1251 (the de facto standard for Russian txt).
func ParseTXT(r io.Reader) (*FB2Text, error) {
	raw, err := io.ReadAll(io.LimitReader(r, txtMaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("txt read: %w", err)
	}
	truncated := int64(len(raw)) > txtMaxSize
	if truncated {
		raw = trimIncompleteUTF8(raw[:txtMaxSize])
	}

	text := string(raw)
	if !utf8.Valid(raw) {
		decoded, err := charmap.Windows1251.NewDecoder().Bytes(raw)
		if err != nil {
			return nil, fmt.Errorf("txt decode: %w", err)
		}
		text = string(decoded)
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimPrefix(text, "\uFEFF")

	// Paragraphs: split on blank lines; if there are none (one line = one
	// paragraph), split on single newlines.
	paragraphs := splitParagraphs(text)

	res := &FB2Text{Notes: map[string]string{}}
	var sb strings.Builder
	var chars int
	flush := func() {
		if sb.Len() == 0 {
			return
		}
		res.Chapters = append(res.Chapters, FB2Chapter{HTML: sb.String()})
		sb.Reset()
		chars = 0
	}
	for _, p := range paragraphs {
		sb.WriteString("<p>" + html.EscapeString(p) + "</p>")
		chars += utf8.RuneCountInString(p)
		if chars >= txtChapterChars {
			flush()
		}
	}
	flush()

	if len(res.Chapters) == 0 {
		return nil, fmt.Errorf("txt: empty file")
	}
	return res, nil
}

// trimIncompleteUTF8 drops up to 3 trailing bytes if raw ends mid-rune, so
// valid UTF-8 text truncated at txtMaxSize is not misclassified as CP1251.
func trimIncompleteUTF8(raw []byte) []byte {
	n := len(raw)
	for i := 1; i <= 3 && i <= n; i++ {
		if utf8.RuneStart(raw[n-i]) {
			if !utf8.FullRune(raw[n-i:]) {
				return raw[:n-i]
			}
			return raw
		}
	}
	return raw
}

func splitParagraphs(text string) []string {
	var blocks []string
	if strings.Contains(text, "\n\n") {
		blocks = strings.Split(text, "\n\n")
	} else {
		blocks = strings.Split(text, "\n")
	}
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		b = strings.TrimSpace(strings.ReplaceAll(b, "\n", " "))
		if b != "" {
			out = append(out, b)
		}
	}
	return out
}
