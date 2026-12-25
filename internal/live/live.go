// Package live splits text into sentences for live encryption. The editor in
// web/sentences.js follows the same rules; both are tested against
// testdata/sentences.json.
package live

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Seg is a piece of text. Plain pieces (white space, stray punctuation) stay
// readable. Soft marks a sentence that was ended by a line break, or not at
// all, rather than by a full stop.
type Seg struct {
	Text  string `json:"t"`
	Plain bool   `json:"p,omitempty"`
	Soft  bool   `json:"s,omitempty"`
}

const (
	enders  = ".!?…\u037e؟।"
	wide    = "。！？｡" // these need no space after them
	closers = `"'”’»)]}`
)

func isEnd(r rune) bool { return strings.ContainsRune(enders, r) || strings.ContainsRune(wide, r) }

// closes reports whether r ends a sentence, given the text that follows.
// The point in 3.14 or droo.foo does not.
func closes(r rune, rest string) bool {
	if strings.ContainsRune(wide, r) {
		return true
	}
	if !strings.ContainsRune(enders, r) {
		return false
	}
	n, _ := utf8.DecodeRuneInString(rest)
	return rest == "" || unicode.IsSpace(n) || isEnd(n) || strings.ContainsRune(closers, n)
}

// Split cuts text into sentences and the plain pieces between them. Joining
// all pieces gives back the text.
func Split(text string) []Seg {
	var out []Seg
	plain := func(s string) {
		if s == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Plain {
			out[n-1].Text += s
			return
		}
		out = append(out, Seg{Text: s, Plain: true})
	}
	for text != "" {
		start := strings.IndexFunc(text, func(r rune) bool { return !unicode.IsSpace(r) })
		if start < 0 {
			plain(text)
			break
		}
		plain(text[:start])
		text = text[start:]
		end, soft := len(text), true
		for i, r := range text {
			if r == '\n' {
				end = i
				break
			}
			if j := i + utf8.RuneLen(r); closes(r, text[j:]) {
				for j < len(text) {
					n, w := utf8.DecodeRuneInString(text[j:])
					if !isEnd(n) && !strings.ContainsRune(closers, n) {
						break
					}
					j += w
				}
				end, soft = j, false
				break
			}
		}
		s := text[:end]
		text = text[end:]
		tail := ""
		if soft {
			t := strings.TrimRightFunc(s, unicode.IsSpace)
			s, tail = t, s[len(t):]
		}
		if strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
			out = append(out, Seg{Text: s, Soft: soft})
		} else {
			plain(s)
		}
		plain(tail)
	}
	return out
}
