package clientgen

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// initialisms are written in upper case when they form a whole word, as
// golint and the Go style guide suggest.
var initialisms = map[string]bool{
	"API": true, "ASCII": true, "CPU": true, "CSS": true, "DNS": true, "EOF": true,
	"GUID": true, "HTML": true, "HTTP": true, "HTTPS": true, "ID": true, "IP": true,
	"JSON": true, "JWT": true, "OS": true, "QPS": true, "RAM": true, "RPC": true,
	"SQL": true, "SSH": true, "TCP": true, "TLS": true, "TTL": true, "UDP": true,
	"UI": true, "URI": true, "URL": true, "UTF8": true, "UUID": true, "VM": true,
	"XML": true,
}

// words splits s on non-alphanumerics and on lower-to-upper case changes:
// "user.UpsertRequest" -> [user Upsert Request], "x-request-id" -> [x request
// id], "HTTPServer" -> [HTTPServer] (runs of capitals stay together).
func words(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, string(cur))
			cur = cur[:0]
		}
	}
	rs := []rune(s)
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) && unicode.IsLower(rs[i-1]) {
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return out
}

// goName turns an identifier-ish string into an exported Go name:
// "user.UpsertRequest" -> "UserUpsertRequest", "x-correlation-id" ->
// "XCorrelationID", "deletedCount" -> "DeletedCount", "JsonError" ->
// "JSONError".
func goName(s string) string {
	var b strings.Builder
	for _, w := range words(s) {
		if up := strings.ToUpper(w); initialisms[up] {
			b.WriteString(up)
			continue
		}
		// Plural initialisms: ids -> IDs, urls -> URLs.
		if up := strings.ToUpper(w); len(up) > 2 && up[len(up)-1] == 'S' && initialisms[up[:len(up)-1]] {
			b.WriteString(up[:len(up)-1] + "s")
			continue
		}
		rs := []rune(w)
		rs[0] = unicode.ToUpper(rs[0])
		b.WriteString(string(rs))
	}
	out := b.String()
	if out == "" {
		return "X"
	}
	// The name must be exported, or encoding/json skips the field: a digit
	// or a letter without an upper case (名前) gets an X prefix.
	if first, _ := utf8.DecodeRuneInString(out); !unicode.IsUpper(first) {
		out = "X" + out
	}
	return out
}

// namer hands out unique names within one scope.
type namer map[string]bool

func (n namer) take(name string) string {
	if !n[name] {
		n[name] = true
		return name
	}
	for i := 2; ; i++ {
		c := name + strconv.Itoa(i)
		if !n[c] {
			n[c] = true
			return c
		}
	}
}
