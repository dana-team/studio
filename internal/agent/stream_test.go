package agent

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func feedAll(chunks []string) (path, text string, ok bool) {
	var f FileStreamer
	var b strings.Builder
	ok = true
	for _, c := range chunks {
		p, d := f.Feed(c)
		if !utf8.ValidString(d) {
			ok = false
		}
		b.WriteString(d)
		path = p
	}
	return path, b.String(), ok
}

func TestFileStreamer(t *testing.T) {
	cases := []struct{ name, args, path, content string }{
		{"escapes and raw utf8", `{"path":"web/a.ts","content":"a\"b\\\né😀"}`, "web/a.ts", "a\"b\\\né😀"},
		{"unicode escapes and surrogate pair", `{"path":"x\/y.ts","content":"é😀\tA"}`, "x/y.ts", "é😀\tA"},
		{"content before path", `{"content":"xyz","path":"p.ts"}`, "p.ts", "xyz"},
		{"other keys skipped", ` { "mode" : {"a":[1,"}\""]}, "path":"q", "n": -1.5e3, "content":"ok" } `, "q", "ok"},
		{"lone high surrogate", `{"path":"z","content":"\ud83dA"}`, "z", "�A"},
	}
	for _, c := range cases {
		// Whole, then split at every byte boundary into two and three chunks.
		if p, txt, ok := feedAll([]string{c.args}); p != c.path || txt != c.content || !ok {
			t.Fatalf("%s whole: path %q text %q valid %v", c.name, p, txt, ok)
		}
		for i := 0; i <= len(c.args); i++ {
			if p, txt, ok := feedAll([]string{c.args[:i], c.args[i:]}); p != c.path || txt != c.content || !ok {
				t.Fatalf("%s split at %d: path %q text %q valid %v", c.name, i, p, txt, ok)
			}
			for j := i; j <= len(c.args); j++ {
				if p, txt, ok := feedAll([]string{c.args[:i], c.args[i:j], c.args[j:]}); p != c.path || txt != c.content || !ok {
					t.Fatalf("%s split at %d,%d: path %q text %q", c.name, i, j, p, txt)
				}
			}
		}
	}
}

func TestFileStreamer_PathKnownBeforeContentEnds(t *testing.T) {
	var f FileStreamer
	if p, d := f.Feed(`{"path":"a.ts","content":"hel`); p != "a.ts" || d != "hel" {
		t.Fatalf("got %q %q", p, d)
	}
	if p, d := f.Feed(`lo"}`); p != "a.ts" || d != "lo" {
		t.Fatalf("got %q %q", p, d)
	}
}
