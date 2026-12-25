package vault

import (
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	maxSnips = 3
	context  = 60 // characters around a match
)

// Part is a piece of a snippet; Hit marks the matched words.
type Part struct {
	Text string `json:"t"`
	Hit  bool   `json:"h,omitempty"`
}

// Hit is one day that matched.
type Hit struct {
	Date  string   `json:"date"`
	Words int      `json:"words"`
	Count int      `json:"count"`
	Snips [][]Part `json:"snips"`
}

// folded is text prepared for comparison: lower case, without accents, with a
// map from each folded byte back to the original.
type folded struct {
	s   string
	pos []int
}

func fold(s string) folded {
	var b strings.Builder
	b.Grow(len(s))
	pos := make([]int, 0, len(s)+1)
	put := func(r rune, at int) {
		if unicode.Is(unicode.Mn, r) {
			return
		}
		r = unicode.ToLower(r)
		switch r {
		case 'ς':
			r = 'σ'
		case '’', '‘':
			r = '\''
		case '\u00a0', '\n', '\t':
			r = ' '
		}
		n := b.Len()
		b.WriteRune(r)
		for ; n < b.Len(); n++ {
			pos = append(pos, at)
		}
	}
	for i, r := range s {
		if r < utf8.RuneSelf {
			put(r, i)
			continue
		}
		for _, d := range norm.NFD.String(string(r)) {
			put(d, i)
		}
	}
	return folded{b.String(), append(pos, len(s))}
}

// query is a parsed keyword search: all of must, none of not.
type query struct{ must, not []string }

func parseQuery(in string) query {
	var q query
	add := func(term string, neg bool) {
		term = strings.Join(strings.Fields(fold(term).s), " ")
		if term == "" {
			return
		}
		if neg {
			q.not = append(q.not, term)
		} else {
			q.must = append(q.must, term)
		}
	}
	in = strings.NewReplacer("“", `"`, "”", `"`, "„", `"`, "«", `"`, "»", `"`).Replace(in)
	for in = strings.TrimSpace(in); in != ""; in = strings.TrimSpace(in) {
		neg := false
		if len(in) > 1 && in[0] == '-' {
			neg, in = true, in[1:]
		}
		if in[0] == '"' {
			phrase, rest, _ := strings.Cut(in[1:], `"`)
			add(phrase, neg)
			in = rest
			continue
		}
		end := strings.IndexFunc(in, unicode.IsSpace)
		if end < 0 {
			end = len(in)
		}
		add(in[:end], neg)
		in = in[end:]
	}
	return q
}

type span struct{ a, b int }

// match returns the matched spans, or false if the text does not qualify.
func (q query) match(text string) ([]span, bool) {
	f := fold(text)
	for _, t := range q.not {
		if strings.Contains(f.s, t) {
			return nil, false
		}
	}
	var hits []span
	for _, t := range q.must {
		found := false
		for from := 0; ; {
			i := strings.Index(f.s[from:], t)
			if i < 0 {
				break
			}
			found = true
			a, b := from+i, from+i+len(t)
			hits = append(hits, span{f.pos[a], f.pos[b]})
			from = b
		}
		if !found {
			return nil, false
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].a < hits[j].a })
	return hits, true
}

func snippets(text string, hits []span) [][]Part {
	out := [][]Part{}
	for i := 0; i < len(hits) && len(out) < maxSnips; {
		a := back(text, hits[i].a, context)
		end := forward(text, hits[i].b, context)
		var parts []Part
		if a > 0 {
			parts = append(parts, Part{Text: "…"})
		}
		at := a
		for ; i < len(hits) && hits[i].a < end; i++ {
			h := hits[i]
			if h.b <= at {
				continue
			}
			h.a = max(h.a, at)
			parts = append(parts, Part{Text: text[at:h.a]}, Part{Text: text[h.a:h.b], Hit: true})
			at = h.b
			end = max(end, at)
		}
		parts = append(parts, Part{Text: text[at:end]})
		if end < len(text) {
			parts = append(parts, Part{Text: "…"})
		}
		out = append(out, parts)
	}
	return out
}

func back(s string, i, n int) int {
	for ; n > 0 && i > 0; n-- {
		_, w := utf8.DecodeLastRuneInString(s[:i])
		i -= w
	}
	return i
}

func forward(s string, i, n int) int {
	for ; n > 0 && i < len(s); n-- {
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return i
}

// Search finds days by keywords, by date, or both. Empty bounds are open. The
// diary is decrypted a day at a time, and each text is dropped right after.
func (v *Vault) Search(words, from, to string) ([]Hit, error) {
	q := parseQuery(words)
	if len(q.must)+len(q.not) > 0 {
		<-v.packs
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed {
		return nil, errClosed
	}
	var dates []string
	for _, d := range v.datesLocked() {
		if (from == "" || d >= from) && (to == "" || d <= to) && v.ix.Days[d].Chars > 0 {
			dates = append(dates, d)
		}
	}
	hits := []Hit{}
	if len(q.must)+len(q.not) == 0 {
		for _, d := range dates {
			day := v.ix.Days[d]
			hits = append(hits, Hit{Date: d, Words: day.Words, Snips: [][]Part{{{Text: day.Title}}}})
		}
	} else {
		var mu sync.Mutex
		parallel(len(dates), func(i int) {
			d := dates[i]
			e, _, _, err := v.getLocked(d)
			if err != nil || e == nil {
				return // unreadable, and reported by the integrity check
			}
			spans, ok := q.match(e.Text)
			if !ok {
				return
			}
			h := Hit{Date: d, Words: v.ix.Days[d].Words, Count: len(spans), Snips: snippets(e.Text, spans)}
			if len(spans) == 0 {
				h.Snips = [][]Part{{{Text: v.ix.Days[d].Title}}}
			}
			mu.Lock()
			hits = append(hits, h)
			mu.Unlock()
		})
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Date > hits[j].Date })
	return hits, nil
}
