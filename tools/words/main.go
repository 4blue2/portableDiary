// Command words makes internal/spell/words.gz, the English word list of the
// spell checker, from two Hunspell dictionaries and a list of common words.
// The result is part of the source, so this is only needed to update it:
//
//	npm pack dictionary-en@4.0.0 dictionary-en-gb@3.0.0 wordlist-english@1.2.1
//	(unpack each into a folder of that name)
//	go run ./tools/words <folder that holds the three>
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"portablediary/internal/spell"
)

// Words of daily life that the dictionaries are too old or too formal for.
const extra = `wifi Wi-Fi WhatsApp YouTube Instagram TikTok Facebook Netflix Spotify iPhone iPad Android Airbnb Uber Reddit Telegram Gmail PayPal LinkedIn ChatGPT AI
Covid COVID coronavirus lockdown lockdowns selfie selfies emoji emojis podcast podcasts livestream vlog vlogs vlogger influencer influencers hashtag hashtags screenshot screenshots smartphone smartphones smartwatch
cryptocurrency cryptocurrencies bitcoin app apps blog blogs blogging blogged email emails emailed emailing online offline laptop laptops tablet unfollow unfriend repost retweet voicemail
ok okay yeah yep yup nope nah hmm ugh wow meh haha hahaha lol omg btw gonna wanna gotta kinda sorta dunno lemme gimme cuz mum mums mom moms dad dads grandma grandpa grandmas grandpas nan nana auntie bestie besties hubby kiddo kiddos
brunch hangry binge binged bingeing gluten vegan vegans quinoa avocado smoothie smoothies latte lattes espresso espressos cappuccino hummus feta halloumi souvlaki tzatziki gyros moussaka ouzo
Pilates Zumba workout workouts burpees CrossFit triathlon barista baristas flatmate flatmates roommate roommates staycation glamping daycare babysit babysitting babysat multitasking
workspace coworker coworkers freelancer freelancers startup startups backend frontend onboarding upskill rebrand rebranding checklist checklists todo journaling journaled mindfulness heartbroken overthinking overthink overthought
hometown meltdown meltdowns hangout hangouts sleepover sleepovers takeaway takeaways takeout parmesan cheddar mozzarella champagne prosecco bolognese panini paninis tiramisu`

// Rare words that in a diary are nearly always a slip: can't, won't, calendar, and so on.
const remove = `cant wont whats hows wheres calender ort te ti teat hte ist ans tho thru nite lite alright's`

type affix struct {
	cross bool
	rules []rule
}
type rule struct {
	strip, add string
	cond       *regexp.Regexp
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func lines(name string) []string {
	b, err := os.ReadFile(name)
	check(err)
	return strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
}

// expand lists every form of every word in a Hunspell dictionary.
func expand(dir string) (words, taboo map[string]bool) {
	pfx, sfx := map[byte]*affix{}, map[byte]*affix{}
	for _, l := range lines(filepath.Join(dir, "index.aff")) {
		f := strings.Fields(l)
		if len(f) < 4 || f[0] != "PFX" && f[0] != "SFX" {
			continue
		}
		set := sfx
		if f[0] == "PFX" {
			set = pfx
		}
		a := set[f[1][0]]
		if a == nil { // the head line: PFX A Y 1
			set[f[1][0]] = &affix{cross: f[2] == "Y"}
			continue
		}
		zero := func(s string) string { return strings.TrimPrefix(s, "0") }
		cond := "(?:" + f[4] + ")$"
		if f[0] == "PFX" {
			cond = "^(?:" + f[4] + ")"
		}
		a.rules = append(a.rules, rule{zero(f[2]), zero(f[3]), regexp.MustCompile(cond)})
	}
	words, taboo = map[string]bool{}, map[string]bool{}
	for _, l := range lines(filepath.Join(dir, "index.dic"))[1:] {
		word, flags, _ := strings.Cut(strings.TrimSpace(l), "/")
		if word == "" || strings.ContainsAny(word, "0123456789") {
			continue
		}
		put := func(w string) {
			words[w] = true
			if strings.Contains(flags, "!") {
				taboo[w] = true
			}
		}
		put(word)
		suffixed := func(base string, crossOnly bool) {
			for i := range len(flags) {
				a := sfx[flags[i]]
				if a == nil || flags[i] == 'M' || crossOnly && !a.cross { // M is 's, which the checker knows as a rule
					continue
				}
				for _, r := range a.rules {
					if r.cond.MatchString(base) && strings.HasSuffix(base, r.strip) {
						put(strings.TrimSuffix(base, r.strip) + r.add)
					}
				}
			}
		}
		suffixed(word, false)
		for i := range len(flags) {
			a := pfx[flags[i]]
			if a == nil {
				continue
			}
			for _, r := range a.rules {
				if r.cond.MatchString(word) && strings.HasPrefix(word, r.strip) {
					w := r.add + strings.TrimPrefix(word, r.strip)
					put(w)
					if a.cross {
						suffixed(w, true)
					}
				}
			}
		}
	}
	return words, taboo
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run ./tools/words <folder with the three packages>")
	}
	src := os.Args[1]
	us, bad1 := expand(filepath.Join(src, "dictionary-en", "package"))
	uk, bad2 := expand(filepath.Join(src, "dictionary-en-gb", "package"))
	for w := range strings.FieldsSeq(extra) {
		us[w], uk[w] = true, true
	}
	for w := range strings.FieldsSeq(remove) {
		delete(us, w)
		delete(uk, w)
	}

	// How common a word is: 0 for the most common ones, 6 for the rarest.
	levels := []string{"10", "20", "35", "40", "50", "55", "60"}
	common := map[string]int{}
	for i := len(levels) - 1; i >= 0; i-- {
		for _, set := range []string{"english", "american", "british"} {
			b, err := os.ReadFile(filepath.Join(src, "wordlist-english", "package", set+"-words-"+levels[i]+".json"))
			check(err)
			var list []string
			check(json.Unmarshal(b, &list))
			for _, w := range list {
				common[w] = i
			}
		}
	}
	for w := range strings.FieldsSeq(extra) {
		common[w] = min(3, max(1, common[w]))
	}

	all := map[string]byte{}
	for w := range us {
		all[w] |= spell.US
	}
	for w := range uk {
		all[w] |= spell.UK
	}
	list := make([]string, 0, len(all))
	for w := range all {
		list = append(list, w)
	}
	slices.Sort(list)

	// One line per word: how many letters it shares with the line before, the
	// rest of the word, and a character for region and frequency.
	var out bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
	w := bufio.NewWriter(gz)
	prev, count := "", map[string]int{}
	for _, s := range list {
		level, ok := common[s]
		switch {
		case bad1[s] || bad2[s]:
			level = spell.Taboo
		case !ok && strings.Contains(s, "'"):
			level = 1 // contractions
		case !ok && unicode.IsUpper([]rune(s)[0]):
			level = 4 // names
		case !ok:
			level = 5
		}
		n := 0
		for n < len(s) && n < len(prev) && s[n] == prev[n] && n < 60 {
			n++
		}
		w.WriteByte(byte('0' + n))
		w.WriteString(s[n:])
		w.WriteByte(all[s]<<3 | byte(level)) // 8 to 31, which no word contains
		prev = s
		count[fmt.Sprintf("region %d", all[s])]++
		count[fmt.Sprintf("level %d", level)]++
	}
	check(w.Flush())
	check(gz.Close())
	check(os.WriteFile(filepath.Join("internal", "spell", "words.gz"), out.Bytes(), 0o644))
	lic, err := os.ReadFile(filepath.Join(src, "dictionary-en", "package", "license"))
	check(err)
	check(os.WriteFile(filepath.Join("internal", "spell", "LICENSE.txt"), bytes.ReplaceAll(lic, []byte("\r\n"), []byte("\n")), 0o644))
	fmt.Println(len(list), "words,", out.Len()/1024, "KB,", count)
}
