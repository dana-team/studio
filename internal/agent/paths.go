package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxPathLen = 512

// CleanPath checks a path the model gave and returns it in canonical form:
// relative, slash-separated, inside the app's source and free of control
// characters. A leading "./" is stripped. The template's own rules
// (Template.Writable) are applied after this, by the tools that write.
func CleanPath(p string) (string, error) {
	p = strings.TrimPrefix(p, "./")
	switch {
	case p == "":
		return "", fmt.Errorf("path is empty")
	case len(p) > maxPathLen:
		return "", fmt.Errorf("path is longer than %d bytes", maxPathLen)
	case !utf8.ValidString(p):
		return "", fmt.Errorf("path is not valid UTF-8")
	case strings.HasPrefix(p, "/"):
		return "", fmt.Errorf("%q is absolute; give a path relative to the app's root", p)
	case strings.Contains(p, `\`):
		return "", fmt.Errorf("%q contains a backslash; use / between folders", p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%q contains a control character", p)
		}
	}
	parts := strings.Split(p, "/")
	for _, s := range parts {
		switch s {
		case "", ".", "..":
			return "", fmt.Errorf("%q is not a clean path inside the app (empty, . or .. segment)", p)
		case ".git", "node_modules":
			return "", fmt.Errorf("%q is inside %s, which is not part of the app's source", p, s)
		}
	}
	if parts[0] == "dist" || parts[0] == ".data" {
		return "", fmt.Errorf("%q is inside %s/, which the app writes at run time", p, parts[0])
	}
	return p, nil
}
