package spell

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

var both = Speller{Region: US | UK}

func wrong(s Speller, text string) []string {
	out, units := []string{}, utf16.Encode([]rune(text))
	r := s.Check(text)
	for i := 0; i < len(r); i += 2 {
		out = append(out, string(utf16.Decode(units[r[i]:r[i+1]])))
	}
	return out
}

func expect(t *testing.T, s Speller, text string, want ...string) {
	t.Helper()
	if got := wrong(s, text); !slices.Equal(got, want) && len(got)+len(want) > 0 {
		t.Errorf("%q: %q, want %q", text, got, want)
	}
}

func TestAnOrdinaryPageHasNoMistakes(t *testing.T) {
	expect(t, both, `Woke up at 7:30, groggy and grumpy. Skipped breakfast, grabbed a cappuccino and caught the bus just in time.
The meeting dragged on for ages; nobody had read the spreadsheet, so I ended up explaining everything twice. My boss's idea of a "quick chat" is forty-five minutes!
Mum phoned at lunchtime. She'd been to the dentist, and the neighbours' dog had dug up her flowerbeds again. I told her we'd visit on Saturday if the weather's decent.
After work I went for a jog along the seafront, then cooked spaghetti with garlic, courgettes and far too much parmesan. Watched two episodes of something forgettable on Netflix and replied to a few WhatsApp messages.
I'm worried about money, honestly. The boiler's making that gurgling noise again and the plumber can't come before the 14th. Couldn't sleep, so I'm writing this instead.
Things I'm grateful for: Sarah, the sunshine, a decent cup of coffee, and the fact that tomorrow's Friday. Good night, diary. x`)
}

func TestMistakesAreFoundWhereTheyAre(t *testing.T) {
	expect(t, both, "I dont beleive it.  Teh end", "dont", "beleive", "Teh")
	expect(t, both, "😀 recieve 𝒳 seperate", "recieve", "seperate") // two units each
	expect(t, both, "(wierd) \"definately\", 'untill' its—realy...neccessary/occured", "wierd", "definately", "untill", "realy", "neccessary", "occured")
	expect(t, both, "Then i went. I cant, he wont, whats that? Im, youre, alot", "i", "cant", "wont", "whats", "Im", "youre", "alot")
	expect(t, both, "THis london on monday", "THis", "london", "monday")
	expect(t, both, "")
	expect(t, both, " \n\t ")
}

func TestWhatIsNotAWordIsLeftAlone(t *testing.T) {
	for _, s := range []string{
		"droo.foo https://droo.foo/xyzzy me.qwx@example.com C:\\qwx\\abd /usr/lcoal #tbtqx snake_csae e.g. i.e. a.m. U.S.",
		"10am 3rd mp3 B2B 4x4 20€ 1990s", "NATO BBC USA ASAP McDonald portableDiary", "a b c x",
		"Καλημέρα από την Κρήτη. Привет, こんにちは", "co-worker's well-known anti-hero Wi-Fi e-mail re-read",
		"It’s Maria's and the Joneses’ — mum'll know", "café naïve résumé cafe\u0301 fiancé",
	} {
		expect(t, both, s)
	}
}

func TestAmericanAndBritish(t *testing.T) {
	text := "colour color neighbour neighbor theatre theater travelling traveling"
	expect(t, both, text)
	expect(t, Speller{Region: US}, text, "colour", "neighbour", "theatre", "travelling")
	expect(t, Speller{Region: UK}, text, "color", "neighbor", "theater", "traveling")
	if got := (Speller{Region: US}).Suggest("colour"); got[0] != "color" {
		t.Errorf("colour: %q", got)
	}
}

func TestOwnWords(t *testing.T) {
	s := Speller{Region: US, Own: []string{"Chania", "Xanthippos", "frappe"}}
	expect(t, s, "Xanthippos, XANTHIPPOS and Xanthippos's Frappe in Chania")
	expect(t, s, "xanthippos", "xanthippos")
	if got := s.Suggest("Xantippos"); len(got) == 0 || got[0] != "Xanthippos" {
		t.Errorf("own words must be suggested: %q", got)
	}
}

func TestSuggestions(t *testing.T) {
	first, all := 0, strings.Fields(`beleive>believe recieve>receive teh>the tommorow>tomorrow tomorow>tomorrow definately>definitely definatly>definitely seperate>separate
occured>occurred untill>until wierd>weird freind>friend becuase>because becasue>because wich>which realy>really alot>a_lot dont>don't cant>can't wont>won't didnt>didn't
youre>you're im>I'm ive>I've i>I thier>their accomodate>accommodate embarass>embarrass goverment>government enviroment>environment neccessary>necessary begining>beginning
diffrent>different intresting>interesting suprise>surprise probly>probably calender>calendar truely>truly happend>happened tought>thought throught>through
adress>address beautifull>beautiful wonderfull>wonderful grammer>grammar rythm>rhythm fone>phone enuf>enough nite>night skool>school restaraunt>restaurant resturant>restaurant
vegtable>vegetable excercise>exercise knowlege>knowledge libary>library febuary>February wensday>Wednesday saterday>Saturday monday>Monday london>London iphone>iPhone
infact>in_fact thankyou>thank_you concious>conscious jelous>jealous greatful>grateful familly>family childen>children breakfest>breakfast appartment>apartment buisness>business
gaurd>guard strenght>strength lenght>length hieght>height foriegn>foreign peice>piece feild>field yesturday>yesterday birthay>birthday holliday>holiday arguement>argument
helo>hello wrok>work jsut>just waht>what hwo>how taht>that adn>and nad>and thna>than form>- sleepp>sleep tierd>tired exited>- exausted>exhausted stomache>stomach`)
	n := 0
	for _, p := range all {
		bad, good, _ := strings.Cut(p, ">")
		if good == "-" { // a real word, which no list can recognise as a mistake
			expect(t, both, bad)
			continue
		}
		good = strings.ReplaceAll(good, "_", " ")
		n++
		expect(t, both, bad, bad)
		got := both.Suggest(bad)
		if !slices.Contains(got, good) {
			t.Errorf("%s: %q lacks %q", bad, got, good)
		} else if got[0] == good {
			first++
		} else {
			t.Logf("%s: %q", bad, got)
		}
	}
	if first*100 < n*85 {
		t.Errorf("only %d of %d have the right word first", first, n)
	}
	t.Logf("%d of %d first", first, n)
}

func TestSuggestionsKeepCapitals(t *testing.T) {
	for bad, good := range map[string]string{"Teh": "The", "TOMMOROW": "TOMORROW", "Freind's": "Friend's", "Alot": "A lot", "Dont": "Don't", "cafee": "café"} {
		if got := both.Suggest(bad); !slices.Contains(got, good) && !slices.Contains(got, "cafe") {
			t.Errorf("%s: %q lacks %q", bad, got, good)
		}
	}
}

func TestOddInput(t *testing.T) {
	for _, w := range []string{"", "x", "'", "é", "日本", strings.Repeat("ab", 500), "\xff\xfe", "İi", "ß", "zzzzzzzzqqqq"} {
		both.Suggest(w)
		both.Check(w + " " + w + "'" + w)
	}
}

func FuzzCheck(f *testing.F) {
	f.Add("I dont’ know 😀's 1st co-op. e\u0301")
	f.Fuzz(func(t *testing.T, text string) {
		r, n := both.Check(text), units(text)
		for i, last := 0, 0; i < len(r); i += 2 {
			if r[i] < last || r[i+1] <= r[i] || r[i+1] > n {
				t.Fatalf("%q: bad ranges %v of %d", text, r, n)
			}
			last = r[i+1]
		}
		if len(r) > 0 && len(text) < 60 {
			both.Suggest(text)
		}
	})
}

func TestSpeed(t *testing.T) {
	page := strings.Repeat("Today I beleive the wheather was lovely and we walked along the beach until sunset. ", 1000)
	both.Check("warm up")
	start := time.Now()
	both.Check(page)
	t.Logf("15,000 words: %v", time.Since(start))
	if d := time.Since(start); d > time.Second {
		t.Errorf("checking takes %v", d)
	}
}
