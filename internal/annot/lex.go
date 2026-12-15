// Package annot parses swag-style annotation comments into operations and
// general API information.
package annot

import (
	"fmt"
	"go/token"
	"strings"
)

// Line is one annotation line: `// @Key body`.
type Line struct {
	Key  string // without '@', as written
	Body string // trimmed text after the key
	Pos  token.Position
}

// SplitLine reports whether a raw comment (including the leading "//") is an
// annotation line, and returns its key and body. It accepts exactly what
// swag's formatter accepts: "//", at least one whitespace character, then
// '@' and a non-empty key.
func SplitLine(comment string) (key, body string, ok bool) {
	rest, found := strings.CutPrefix(comment, "//")
	if !found {
		return "", "", false
	}
	trimmed := strings.TrimLeft(rest, " \t\r\n\v\f")
	if len(trimmed) == len(rest) || !strings.HasPrefix(trimmed, "@") {
		return "", "", false
	}
	trimmed = trimmed[1:]
	end := strings.IndexAny(trimmed, " \t\r\n\v\f")
	if end < 0 {
		end = len(trimmed)
	}
	if end == 0 {
		return "", "", false
	}
	key = trimmed[:end]
	body = strings.TrimSpace(trimmed[end:])
	return key, body, true
}

// Diag is a diagnostic tied to a source position.
type Diag struct {
	Pos token.Position
	Msg string
}

func (d Diag) Error() string {
	return fmt.Sprintf("%s: %s", d.Pos, d.Msg)
}

// Diags is a list of diagnostics that implements error.
type Diags []Diag

func (ds Diags) Error() string {
	var b strings.Builder
	for i, d := range ds {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(d.Error())
	}
	return b.String()
}

var closers = map[byte]byte{'"': '"', '(': ')', '{': '}', '[': ']'}

// Fields splits an annotation body on runs of spaces and tabs, keeping
// "quoted strings", (parens), {braces} and [brackets] intact, including
// nested ones. It uses the same rules as swag's formatter.
func Fields(body string) []string {
	var out []string
	start := -1
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c == ' ' || c == '\t' {
			if start >= 0 {
				out = append(out, body[start:i])
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
		if end, ok := closers[c]; ok {
			i = skipGroup(body, i, c, end)
		}
	}
	if start >= 0 {
		out = append(out, body[start:])
	}
	return out
}

// skipGroup returns the index of the byte closing the group opened at i, or
// len(s)-1 if the group is unterminated.
func skipGroup(s string, i int, open, end byte) int {
	n := 1
	for i++; i < len(s); i++ {
		if open != end && s[i] == open {
			n++
		} else if s[i] == end {
			n--
			if n == 0 {
				return i
			}
		}
	}
	return len(s) - 1
}

// Unquote strips one pair of surrounding double quotes. swag descriptions are
// not Go string literals: backslashes are kept as written.
func Unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}
