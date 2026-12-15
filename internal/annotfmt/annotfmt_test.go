package annotfmt

import (
	"bytes"
	"flag"
	"go/format"
	"os"
	"strings"
	"testing"
	"unicode"
)

var update = flag.Bool("update", false, "rewrite golden files")

// TestGolden formats a file with one case per rule, and checks that the
// result is stable under both slopapi fmt and gofmt.
func TestGolden(t *testing.T) {
	in, err := os.ReadFile("testdata/cases.input.go")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Source("cases.go", in)
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile("testdata/cases.golden.go", got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/cases.golden.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("output differs from testdata/cases.golden.go:\n%s", got)
	}
	checkStable(t, got)
}

func checkStable(t *testing.T, formatted []byte) {
	t.Helper()
	again, err := Source("x.go", formatted)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, formatted) {
		t.Errorf("not idempotent:\nonce:\n%s\ntwice:\n%s", formatted, again)
	}
	gofmted, err := format.Source(formatted)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gofmted, formatted) {
		t.Errorf("gofmt changes the output:\nslopapi:\n%s\ngofmt:\n%s", formatted, gofmted)
	}
}

// FuzzFormat builds a gofmt-clean file around arbitrary comment lines and
// checks that formatting is idempotent, gofmt-stable, and keeps every
// non-annotation line in order.
func FuzzFormat(f *testing.F) {
	for _, s := range []string{
		"@Summary x\n@Router /a [get]",
		"Op godoc\n@Param id path string true \"a b\"\n@Success 200 {object} T\n@Router /a/{id} [post]",
		"@title T\n@version 1\n@description   spaced   out",
		"text\n@Failure 400,404 {object} map[string]T \"x {y}\"\n- list item\n@Router /x [get]",
		"@Param q query []string false \"(unbalanced\"\n@Router /q [get]",
		"\t@Summary\t\tindented already\n@Router\t/i [get]",
	} {
		f.Add(s, true)
		f.Add(s, false)
	}
	f.Fuzz(func(t *testing.T, lines string, doc bool) {
		var b strings.Builder
		b.WriteString("package p\n\n")
		for _, l := range strings.Split(lines, "\n") {
			if strings.ContainsAny(l, "\r\x00") || strings.Contains(l, "*/") {
				return
			}
			b.WriteString("// " + l + "\n")
		}
		if !doc {
			b.WriteString("\n")
		}
		b.WriteString("func F() {}\n")
		src, err := format.Source([]byte(b.String()))
		if err != nil {
			return
		}
		// gofmt is not idempotent on some inputs (it rewrites `` into curly
		// quotes one pair per pass); skip those, they are not ours.
		if again, _ := format.Source(src); !bytes.Equal(again, src) {
			return
		}
		out, err := Source("f.go", src)
		if err != nil {
			t.Fatal(err)
		}
		checkStable(t, out)
		// gofmt's doc comment printer re-indents text, adds or drops blank
		// lines, turns lone lines into headings, renumbers lists and curls
		// quotes. Compare only letters and digits, in order.
		norm := func(l string) string {
			return strings.Join(strings.FieldsFunc(l, func(r rune) bool {
				return !unicode.IsLetter(r) && !unicode.IsDigit(r)
			}), " ")
		}
		var kept []string
		for _, l := range strings.Split(string(src), "\n") {
			if !strings.Contains(l, "@") && norm(l) != "" {
				kept = append(kept, norm(l))
			}
		}
		rest := strings.Split(string(out), "\n")
		for _, l := range kept {
			i := 0
			for i < len(rest) && norm(rest[i]) != l {
				i++
			}
			if i == len(rest) {
				t.Fatalf("line %q lost or reordered:\n%s", l, out)
			}
			rest = rest[i+1:]
		}
	})
}

// TestLineEndings formats a CRLF file and keeps CRLF on every line.
func TestLineEndings(t *testing.T) {
	src := strings.ReplaceAll("package p\n\n// Op godoc\n// @Summary  x\n// @Router /a [get]\nfunc Op() {}\n", "\n", "\r\n")
	out, err := Source("crlf.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(out, []byte(src)) {
		t.Fatal("nothing was formatted")
	}
	if n := bytes.Count(out, []byte("\n")); n != bytes.Count(out, []byte("\r\n")) {
		t.Errorf("mixed line endings:\n%q", out)
	}
}
