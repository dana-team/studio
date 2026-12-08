package gitlab

import (
	"bytes"
	"slices"
)

// threeWay merges two trees that both came from base, per file:
//   - changed on one side only (including a deletion) → that side;
//   - the same on both sides → kept;
//   - different on both sides → a conflict. A text file is replaced by the
//     whole of ours and theirs between conflict markers (a side that deleted
//     it is empty); a binary file (any NUL byte) keeps ours.
//
// Ours is the branch merged into, theirs the branch merged from. Unlike the
// git CLI it never merges two edits of different lines of one file: those
// conflict too (go-git v5 has no content merge).
func threeWay(base, ours, theirs map[string][]byte, oursLabel, theirsLabel string) (map[string][]byte, []string) {
	paths := map[string]bool{}
	for _, t := range []map[string][]byte{base, ours, theirs} {
		for p := range t {
			paths[p] = true
		}
	}
	out := map[string][]byte{}
	var conflicts []string
	for p := range paths {
		b, inBase := base[p]
		o, inOurs := ours[p]
		t, inTheirs := theirs[p]
		same := func(x []byte, inX bool, y []byte, inY bool) bool { return inX == inY && bytes.Equal(x, y) }
		switch {
		case same(o, inOurs, t, inTheirs):
			if inOurs {
				out[p] = o
			}
		case same(b, inBase, o, inOurs): // only theirs changed
			if inTheirs {
				out[p] = t
			}
		case same(b, inBase, t, inTheirs): // only ours changed
			if inOurs {
				out[p] = o
			}
		default:
			conflicts = append(conflicts, p)
			if bytes.IndexByte(o, 0) >= 0 || bytes.IndexByte(t, 0) >= 0 {
				if inOurs {
					out[p] = o
				}
				continue
			}
			var buf bytes.Buffer
			buf.WriteString("<<<<<<< " + oursLabel + "\n")
			writeLines(&buf, o)
			buf.WriteString("=======\n")
			writeLines(&buf, t)
			buf.WriteString(">>>>>>> " + theirsLabel + "\n")
			out[p] = buf.Bytes()
		}
	}
	slices.Sort(conflicts)
	return out, conflicts
}

func writeLines(buf *bytes.Buffer, b []byte) {
	buf.Write(b)
	if len(b) > 0 && b[len(b)-1] != '\n' {
		buf.WriteByte('\n')
	}
}
