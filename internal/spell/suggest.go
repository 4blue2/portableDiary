package spell

import (
	"cmp"
	"hash/fnv"
	"math/bits"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const most = 6 // suggestions

// All costs are in tenths of a wrong letter.
var (
	rare   = [8]int{0, 3, 7, 10, 12, 13, 15} // by how common a word is
	groups = []string{"aeiouy", "ckqs", "szc", "fv", "gj", "bp", "dt", "mn", "vw"}
	rows   = []string{"qwertyuiop", "asdfghjkl", "zxcvbnm"}
)

// swap[a][b] is what it costs to have typed a instead of b.
var swap = sync.OnceValue(func() *[128][128]int {
	var t [128][128]int
	for a := range t {
		for b := range t[a] {
			if a != b {
				t[a][b] = 12
			}
		}
	}
	set := func(a, b byte, c int) {
		if a != b && t[a][b] > c {
			t[a][b], t[b][a] = c, c
		}
	}
	for r, row := range rows {
		for i := range row {
			if i > 0 {
				set(row[i], row[i-1], 8)
			}
			if r > 0 { // the row above is shifted to the left
				set(row[i], rows[r-1][i], 9)
				if i+1 < len(rows[r-1]) {
					set(row[i], rows[r-1][i+1], 9)
				}
			}
		}
	}
	for i, g := range groups {
		for a := range len(g) {
			for b := range a {
				if i == 0 {
					set(g[a], g[b], 6)
				} else {
					set(g[a], g[b], 7)
				}
			}
		}
	}
	return &t
})

func bag(w []byte) (b uint32) {
	for _, c := range w {
		if c |= 0x20; c >= 'a' && c <= 'z' {
			b |= 1 << (c - 'a')
		}
	}
	return b
}

// distance is the cost of having typed q for w, both in lower case, or more
// than limit if it exceeds that.
func distance(q, w string, limit int) int {
	var buf [3][48]int
	if len(w) >= len(buf[0]) || len(q) >= len(buf[0]) {
		return limit + 1
	}
	t := swap()
	two, one, row := &buf[0], &buf[1], &buf[2]
	drop := func(s string, i int) int { // a letter that one side has too many
		switch {
		case s[i] == '\'':
			return 3
		case i > 0 && s[i] == s[i-1]:
			return 5
		case i == len(s)-1 && s[i] == 'e':
			return 8
		}
		return 10
	}
	for j := range len(w) {
		one[j+1] = one[j] + drop(w, j)
	}
	for i := range len(q) {
		row[0] = one[0] + drop(q, i)
		best := row[0]
		for j := range len(w) {
			c := min(one[j]+t[q[i]&127][w[j]&127], one[j+1]+drop(q, i), row[j]+drop(w, j))
			if i > 0 && j > 0 && q[i] == w[j-1] && q[i-1] == w[j] && q[i] != w[j] {
				c = min(c, two[j-1]+6)
			}
			row[j+1] = c
			best = min(best, c)
		}
		if best > limit {
			return limit + 1
		}
		two, one, row = one, row, two
	}
	return one[len(w)]
}

// sound turns a word into roughly what it sounds like, so that "fone" finds
// "phone" and "enuf" finds "enough".
func sound(w string) string {
	w = strings.ReplaceAll(w, "'", "")
	for _, p := range [][2]string{{"kn", "n"}, {"gn", "n"}, {"wr", "r"}, {"ps", "s"}, {"wh", "w"}, {"x", "s"}} {
		if s, ok := strings.CutPrefix(w, p[0]); ok {
			w = p[1] + s
			break
		}
	}
	var out []byte
	put := func(c byte) {
		if len(out) == 0 || out[len(out)-1] != c {
			out = append(out, c)
		}
	}
	for i := 0; i < len(w); i++ {
		c, next := w[i], byte(0)
		if i+1 < len(w) {
			next = w[i+1]
		}
		switch c {
		case 'a', 'e', 'i', 'o', 'u', 'y':
			if i == 0 {
				put('a')
			}
		case 'p':
			if next == 'h' {
				put('f')
				i++
			} else {
				put('p')
			}
		case 'g':
			switch {
			case next == 'h' && i+2 == len(w) && i > 1 && w[i-1] == 'u': // enough, though also though
				put('f')
				i++
			case next == 'h':
				i++
			case next == 'e' || next == 'i' || next == 'y':
				put('j')
			default:
				put('k')
			}
		case 'c':
			switch next {
			case 'h':
				put('x')
				i++
			case 'e', 'i', 'y':
				put('s')
			default:
				put('k')
			}
		case 's':
			if next == 'h' || strings.HasPrefix(w[i:], "sio") || strings.HasPrefix(w[i:], "ssio") {
				put('x')
				i++
			} else {
				put('s')
			}
		case 't':
			if strings.HasPrefix(w[i:], "tio") || strings.HasPrefix(w[i:], "tch") {
				put('x')
				i++
			} else {
				put('t')
			}
		case 'q':
			put('k')
		case 'x':
			put('k')
			put('s')
		case 'z':
			put('s')
		case 'v':
			put('f')
		case 'd':
			put('t')
		case 'h', 'w':
			if i == 0 {
				put(c)
			}
		default:
			put(c)
		}
	}
	return string(out)
}

func hash(s string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(s))
	return h.Sum32()
}

var hearing sync.Once

// usual holds frequent slips whose meaning is clear to people, but not from
// the letters alone.
var usual = map[string]string{
	"alot": "a lot", "aswell": "as well", "infact": "in fact", "atleast": "at least", "eachother": "each other", "incase": "in case", "noone": "no one",
	"cant": "can't", "wont": "won't", "whats": "what's", "hows": "how's", "wheres": "where's", "im": "I'm", "ive": "I've", "id": "I'd",
	"wich": "which", "definatly": "definitely", "defiantely": "definitely", "peice": "piece", "nad": "and", "adn": "and", "hte": "the", "ot": "to", "fo": "of",
	"tought": "thought", "thru": "through", "tho": "though", "altho": "although", "fone": "phone", "enuf": "enough", "nite": "night", "tonite": "tonight", "skool": "school",
	"wensday": "Wednesday", "wendsday": "Wednesday", "coz": "because", "pls": "please", "plz": "please", "thx": "thanks", "ur": "your", "ppl": "people", "msg": "message",
	"shouldof": "should have", "wouldof": "would have", "couldof": "could have", "calender": "calendar", "ansd": "and", "abt": "about", "tmrw": "tomorrow",
}

type candidate struct {
	word string
	cost int
}

// Suggest returns the words most likely meant by w, best first.
func (s Speller) Suggest(w string) []string {
	w = plain(w, true)
	suffix := ""
	for _, e := range endings {
		if b, ok := strings.CutSuffix(w, e); ok && len(b) > 1 {
			w, suffix = b, e
			break
		}
	}
	q := strings.ToLower(w)
	if q == "i" {
		return []string{"I"}
	}
	if len(q) < 2 || len(q) > 40 {
		return []string{}
	}
	l := load()
	hearing.Do(func() {
		l.sound = make([]uint32, len(l.tag))
		for i := range l.tag {
			l.sound[i] = hash(sound(strings.ToLower(l.word(i))))
		}
	})
	limit := 16
	switch n := len(q); {
	case n > 9:
		limit = 34
	case n > 6:
		limit = 28
	case n > 4:
		limit = 22
	}
	var list []candidate
	mine, mySound := bag([]byte(q)), hash(sound(q))
	try := func(word string, level int, alike bool) {
		low := strings.ToLower(word)
		max, bonus := limit, 0
		if alike {
			max, bonus = limit+10, 4
		}
		d := distance(q, low, max)
		if d > max {
			return
		}
		if low[0] != q[0] {
			d += 5
		}
		if word != low && d > 0 && w == q { // a name, typed without a capital
			d += 5
		}
		list = append(list, candidate{word, d - bonus + rare[level]})
	}
	for i, tag := range l.tag {
		level, n := int(tag&7), int(l.at[i+1]-l.at[i])
		if tag>>3&s.Region == 0 || level == Taboo || level > 1 && strings.HasSuffix(l.word(i), "'s") {
			continue
		}
		alike := l.sound[i] == mySound
		if diff := n - len(q); diff > 4 || diff < -4 || !alike && bits.OnesCount32(l.bag[i]^mine) > 4 {
			continue
		}
		try(l.word(i), level, alike)
	}
	for _, o := range s.Own {
		try(o, 1, hash(sound(strings.ToLower(o))) == mySound)
	}
	for i := 1; i < len(q); i++ { // two words without the space
		a, b := l.find(q[:i], s.Region), l.find(q[i:], s.Region)
		if a < 0 || b < 0 || i == 1 && q[0] != 'a' || i == len(q)-1 {
			continue
		}
		if x, y := int(l.tag[a]&7), int(l.tag[b]&7); x <= 1 && y <= 2 {
			list = append(list, candidate{q[:i] + " " + q[i:], 9 + rare[x] + rare[y]})
		}
	}
	slices.SortFunc(list, func(a, b candidate) int { return cmp.Or(a.cost-b.cost, strings.Compare(a.word, b.word)) })
	out := []string{}
	if u := usual[q]; u != "" {
		out = append(out, dress(u, w)+suffix)
	}
	for _, c := range list {
		if len(out) == most || c.cost > list[0].cost+22 {
			break
		}
		r := dress(c.word, w) + suffix
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// dress gives a suggestion the capitals of the word it replaces.
func dress(word, like string) string {
	switch {
	case utf8.RuneCountInString(like) > 1 && like == strings.ToUpper(like):
		return strings.ToUpper(word)
	case like[:1] != strings.ToLower(like[:1]) && word == strings.ToLower(word):
		return strings.ToUpper(word[:1]) + word[1:]
	}
	return word
}
