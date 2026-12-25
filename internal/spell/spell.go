// Package spell checks English spelling without any help from outside: the
// words are part of the program, and nothing that is checked leaves it.
package spell

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	US = 1 // American spelling
	UK = 2 // British spelling

	// Taboo marks words that are known but never suggested.
	Taboo = 7
)

//go:embed words.gz
var packed []byte

// License is the licence of the word list.
//
//go:embed LICENSE.txt
var License string

// list is the word list in sorted order. It is unpacked on first use and holds
// all words in one string, which keeps it small.
type list struct {
	text  string
	at    []uint32 // where each word starts, and the end
	tag   []byte   // region<<3 | how common, from 0 (very) to 6 (rare)
	bag   []uint32 // which letters occur, to skip hopeless candidates quickly
	sound []uint32 // hash of what the word sounds like
}

var load = sync.OnceValue(func() *list {
	gz, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		panic(err) // the file is part of the program
	}
	raw, err := io.ReadAll(gz)
	if err != nil {
		panic(err)
	}
	l := &list{at: []uint32{0}}
	text := make([]byte, 0, 1<<20)
	prev := 0
	for i := 0; i < len(raw); i++ {
		start := len(text)
		text = append(text, text[prev:prev+int(raw[i]-'0')]...)
		for i++; raw[i] >= 32; i++ {
			text = append(text, raw[i])
		}
		l.tag = append(l.tag, raw[i])
		l.at = append(l.at, uint32(len(text)))
		l.bag = append(l.bag, bag(text[start:]))
		prev = start
	}
	l.text = string(text)
	return l
})

func (l *list) word(i int) string { return l.text[l.at[i]:l.at[i+1]] }

// find returns the position of w, or -1.
func (l *list) find(w string, region byte) int {
	lo, hi := 0, len(l.tag)
	for lo < hi {
		if m := (lo + hi) / 2; l.word(m) < w {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo < len(l.tag) && l.word(lo) == w && l.tag[lo]>>3&region != 0 {
		return lo
	}
	return -1
}

// Speller checks text in one kind of English, plus the user's own words.
type Speller struct {
	Region byte     // US, UK or both
	Own    []string // sorted
}

// Check returns the misspelled words in text as pairs of start and end, counted
// in UTF-16 units like the text area does.
func (s Speller) Check(text string) []int {
	out := []int{}
	pos := 0 // in UTF-16 units
	for text != "" {
		n := strings.IndexFunc(text, unicode.IsSpace)
		if n < 0 {
			n = len(text)
		}
		chunk := text[:n]
		if n == 0 { // one white space character
			_, n = utf8.DecodeRuneInString(text)
		} else if !technical(chunk) {
			for _, t := range tokens(chunk) {
				if !s.known(chunk[t[0]:t[1]]) && !prefix(chunk, t) && !s.compound(chunk, t) {
					a := pos + units(chunk[:t[0]])
					out = append(out, a, a+units(chunk[t[0]:t[1]]))
				}
			}
		}
		pos += units(text[:n])
		text = text[n:]
	}
	return out
}

func units(s string) (n int) {
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

// technical reports whether a chunk is an address, a file name, a hashtag or
// something else that is not made of words.
func technical(c string) bool {
	if strings.ContainsAny(c, `@\_#`) || strings.Count(c, "/") > 1 || strings.HasPrefix(c, "/") {
		return true
	}
	for i := 1; i < len(c)-1; i++ {
		if c[i] == '.' {
			a, _ := utf8.DecodeLastRuneInString(c[:i])
			b, _ := utf8.DecodeRuneInString(c[i+1:])
			if unicode.IsLetter(a) && unicode.IsLetter(b) { // droo.foo, e.g.
				return true
			}
		}
	}
	return false
}

func apostrophe(r rune) bool { return r == '\'' || r == '’' }

// tokens splits a chunk into words. An apostrophe belongs to a word if there
// are letters on both sides. Anything with a digit in it is left out.
func tokens(c string) (out [][2]int) {
	start, digit := -1, false
	end := func(i int) {
		if start >= 0 && !digit {
			out = append(out, [2]int{start, i})
		}
		start, digit = -1, false
	}
	for i, r := range c {
		switch {
		case unicode.IsLetter(r), unicode.IsMark(r) && start >= 0:
			if start < 0 {
				start = i
			}
		case unicode.IsDigit(r):
			if start < 0 {
				start = i
			}
			digit = true
		case apostrophe(r) && start >= 0:
			if n, _ := utf8.DecodeRuneInString(c[i+utf8.RuneLen(r):]); !unicode.IsLetter(n) {
				end(i)
			}
		default:
			end(i)
		}
	}
	end(len(c))
	return out
}

// prefix allows the first part of words such as co-worker and anti-hero.
func prefix(c string, t [2]int) bool {
	if t[1] >= len(c) || c[t[1]] != '-' {
		return false
	}
	switch strings.ToLower(c[t[0]:t[1]]) {
	case "anti", "bi", "co", "de", "ex", "inter", "mid", "mini", "multi", "non", "post", "pre", "pro", "re", "semi", "sub", "super", "tri", "ultra", "un", "vice":
		return true
	}
	return false
}

// compound allows words that only exist with their hyphen, such as Wi-Fi.
func (s Speller) compound(c string, t [2]int) bool {
	part := func(r rune) bool { return r != '-' && !unicode.IsLetter(r) }
	a, b := strings.LastIndexFunc(c[:t[0]], part)+1, strings.IndexFunc(c[t[1]:], part)
	if b < 0 {
		b = len(c)
	} else {
		b += t[1]
	}
	w := strings.Trim(c[a:b], "-")
	return strings.Contains(w, "-") && load().find(w, s.Region) >= 0
}

// plain brings a word into the form the list uses: straight apostrophes and,
// if fold is set, no accents.
func plain(w string, fold bool) string {
	w = strings.ReplaceAll(norm.NFC.String(w), "’", "'")
	if !fold {
		return w
	}
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(w))
}

var endings = []string{"'s", "'d", "'ll", "'ve", "'re"}

func (s Speller) known(w string) bool {
	for _, r := range w {
		if unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) {
			return true // another alphabet, which this list knows nothing about
		}
	}
	w = plain(w, false)
	if utf8.RuneCountInString(w) == 1 {
		return w != "i"
	}
	if s.has(w) {
		return true
	}
	for _, e := range endings { // Maria's, mum'll
		if b, ok := strings.CutSuffix(w, e); ok && s.has(b) {
			return true
		}
	}
	return false
}

func title(w string) string {
	r, n := utf8.DecodeRuneInString(w)
	return string(unicode.ToUpper(r)) + strings.ToLower(w[n:])
}

func (s Speller) has(w string) bool {
	l := load()
	in := func(w string) bool {
		if _, ok := slices.BinarySearch(s.Own, w); ok {
			return true
		}
		return l.find(w, s.Region) >= 0 || l.find(plain(w, true), s.Region) >= 0
	}
	low := strings.ToLower(w)
	switch w {
	case low:
		return in(w)
	case title(w): // start of a sentence, or a name, or several people of that name
		one, s := strings.CutSuffix(w, "s")
		return in(w) || in(low) || s && (in(one) || in(strings.TrimSuffix(one, "e")))
	case strings.ToUpper(w):
		return in(w) || in(low) || in(title(w)) || utf8.RuneCountInString(w) <= 4 // an abbreviation
	}
	// Capitals in the middle: iPhone and McDonald are fine, THis is not.
	return in(w) || !in(low) && !in(title(w))
}
