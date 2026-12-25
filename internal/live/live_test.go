package live

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	b, err := os.ReadFile("testdata/sentences.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text string
		Segs       []Seg
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := Split(c.Text); !slices.Equal(got, c.Segs) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.Name, got, c.Segs)
		}
	}
}

func FuzzSplit(f *testing.F) {
	f.Add("One. Two\n3.14 ...")
	f.Fuzz(func(t *testing.T, s string) {
		var b strings.Builder
		for _, g := range Split(s) {
			b.WriteString(g.Text)
		}
		if b.String() != s && strings.ToValidUTF8(s, "") == s {
			t.Fatalf("lost text: %q -> %q", s, b.String())
		}
	})
}
