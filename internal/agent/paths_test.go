package agent

import (
	"strings"
	"testing"
)

func TestCleanPath(t *testing.T) {
	bad := []string{
		"", "../x", "a/../../x", "a/..", "/etc/passwd", `a\b`, ".git/config", "x/.git/y",
		"node_modules/x", "web/node_modules/y", "dist/x", "dist", ".data/app.db", "a\x00b", "a\nb",
		"a\x7fb", "a//b", "a/./b", "a/", ".", "./", strings.Repeat("a", 513), "\xff.ts",
	}
	for _, p := range bad {
		if got, err := CleanPath(p); err == nil {
			t.Errorf("CleanPath(%q) = %q, want an error", p, got)
		}
	}
	good := map[string]string{
		"./web/a.tsx":            "web/a.tsx",
		"web/a.tsx":              "web/a.tsx",
		"functions/a/dist/x.js":  "functions/a/dist/x.js",
		"server/dist.ts":         "server/dist.ts",
		strings.Repeat("a", 512): strings.Repeat("a", 512),
		"rcs-app.yaml":           "rcs-app.yaml",
	}
	for in, want := range good {
		if got, err := CleanPath(in); err != nil || got != want {
			t.Errorf("CleanPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
