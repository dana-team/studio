// Package agent is studio's coding agent: the tool loop and its tools.
package agent

import (
	"unicode/utf16"
	"unicode/utf8"
)

// FileStreamer decodes write_file arguments as they stream in, so the UI can
// show the file being written (spec D7). It reads the top-level JSON object
// incrementally: "path" is returned once its string is complete, and the
// "content" string is returned as decoded text deltas. Other keys are skipped.
// A delta never ends inside a UTF-8 sequence.
type FileStreamer struct {
	st    int
	key   []byte
	val   *[]byte // where the current string decodes to; nil discards
	esc   bool
	inU   bool
	hex   []byte
	hi    rune // pending high surrogate, or 0
	depth int  // nested depth while skipping a value
	sStr  bool // inside a string while skipping
	sEsc  bool

	pathBuf []byte
	path    string
	pending []byte // decoded content not yet returned
	scratch []byte
}

const (
	sStart = iota
	sKey
	sKeyStr
	sColon
	sValue
	sValStr
	sSkip
	sComma
	sDone
)

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }

// Feed takes the next piece of the arguments and returns the path (once
// known, else "") and the content decoded since the last call.
func (f *FileStreamer) Feed(delta string) (path, text string) {
	for i := 0; i < len(delta); i++ {
		f.step(delta[i])
	}
	n := validPrefix(f.pending)
	text = string(f.pending[:n])
	f.pending = append(f.pending[:0], f.pending[n:]...)
	return f.path, text
}

// validPrefix is the length of b without a trailing incomplete UTF-8 sequence.
func validPrefix(b []byte) int {
	for back := 1; back <= 3 && back <= len(b); back++ {
		c := b[len(b)-back]
		if c < 0x80 {
			return len(b) // ASCII: nothing incomplete after it
		}
		if c >= 0xC0 { // a lead byte: is its sequence complete?
			need := 2
			if c >= 0xF0 {
				need = 4
			} else if c >= 0xE0 {
				need = 3
			}
			if back < need {
				return len(b) - back
			}
			return len(b)
		}
	}
	return len(b)
}

func (f *FileStreamer) step(b byte) {
	switch f.st {
	case sStart:
		if b == '{' {
			f.st = sKey
		}
	case sKey:
		switch {
		case b == '"':
			f.key = f.key[:0]
			f.val = &f.key
			f.st = sKeyStr
		case b == '}':
			f.st = sDone
		}
	case sKeyStr:
		if f.str(b) {
			f.st = sColon
		}
	case sColon:
		if b == ':' {
			f.st = sValue
		}
	case sValue:
		if isSpace(b) {
			return
		}
		if b == '"' {
			switch string(f.key) {
			case "path":
				f.pathBuf = f.pathBuf[:0]
				f.val = &f.pathBuf
			case "content":
				f.val = &f.pending
			default:
				f.scratch = f.scratch[:0]
				f.val = &f.scratch
			}
			f.st = sValStr
			return
		}
		f.st, f.depth, f.sStr, f.sEsc = sSkip, 0, false, false
		f.skip(b)
	case sValStr:
		if f.str(b) {
			if string(f.key) == "path" {
				f.path = string(f.pathBuf)
			}
			f.st = sComma
		}
	case sSkip:
		f.skip(b)
	case sComma:
		switch b {
		case ',':
			f.st = sKey
		case '}':
			f.st = sDone
		}
	}
}

// skip passes over a non-string value, tracking nesting and strings in it.
func (f *FileStreamer) skip(b byte) {
	switch {
	case f.sStr:
		switch {
		case f.sEsc:
			f.sEsc = false
		case b == '\\':
			f.sEsc = true
		case b == '"':
			f.sStr = false
		}
	case b == '"':
		f.sStr = true
	case b == '{' || b == '[':
		f.depth++
	case b == '}' || b == ']':
		if f.depth == 0 { // '}' closing the top object after a scalar
			f.st = sDone
			return
		}
		f.depth--
		if f.depth == 0 {
			f.st = sComma
		}
	case b == ',' && f.depth == 0:
		f.st = sKey
	}
}

func (f *FileStreamer) put(r rune) {
	if f.hi != 0 {
		f.hi = 0
		*f.val = utf8.AppendRune(*f.val, utf8.RuneError)
	}
	*f.val = utf8.AppendRune(*f.val, r)
}

// str decodes one byte of a JSON string into f.val; true at the closing quote.
func (f *FileStreamer) str(b byte) bool {
	switch {
	case f.inU:
		f.hex = append(f.hex, b)
		if len(f.hex) < 4 {
			return false
		}
		f.inU = false
		r := rune(0)
		for _, h := range f.hex {
			r <<= 4
			switch {
			case h >= '0' && h <= '9':
				r |= rune(h - '0')
			case h >= 'a' && h <= 'f':
				r |= rune(h-'a') + 10
			case h >= 'A' && h <= 'F':
				r |= rune(h-'A') + 10
			default:
				r = utf8.RuneError
			}
		}
		switch {
		case f.hi != 0 && utf16.IsSurrogate(r) && r >= 0xDC00:
			*f.val = utf8.AppendRune(*f.val, utf16.DecodeRune(f.hi, r))
			f.hi = 0
		case utf16.IsSurrogate(r) && r < 0xDC00:
			if f.hi != 0 {
				*f.val = utf8.AppendRune(*f.val, utf8.RuneError)
			}
			f.hi = r
		case utf16.IsSurrogate(r):
			f.put(utf8.RuneError) // lone low surrogate
		default:
			f.put(r)
		}
	case f.esc:
		f.esc = false
		switch b {
		case 'u':
			f.inU, f.hex = true, f.hex[:0]
		case 'n':
			f.put('\n')
		case 't':
			f.put('\t')
		case 'r':
			f.put('\r')
		case 'b':
			f.put('\b')
		case 'f':
			f.put('\f')
		default: // '"', '\\', '/'
			f.put(rune(b))
		}
	case b == '\\':
		f.esc = true
	case b == '"':
		if f.hi != 0 {
			f.hi = 0
			*f.val = utf8.AppendRune(*f.val, utf8.RuneError)
		}
		return true
	default:
		if f.hi != 0 {
			f.hi = 0
			*f.val = utf8.AppendRune(*f.val, utf8.RuneError)
		}
		*f.val = append(*f.val, b) // raw UTF-8 bytes pass through
	}
	return false
}
