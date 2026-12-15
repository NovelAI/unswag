package swagparity

import (
	"bytes"
	"fmt"
	"go/format"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/novelai/slopapi/internal/annotfmt"
	"github.com/swaggo/swag"
)

// pick returns a random element.
func pick[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }

// sp returns random horizontal whitespace.
func sp(r *rand.Rand) string {
	return pick(r, []string{" ", "  ", "\t", " \t", "\t\t", "   "})
}

// block builds a random operation or general-info comment in the shapes
// real swag users write, with random spacing.
func block(r *rand.Rand) string {
	var lines []string
	add := func(parts ...string) {
		var b strings.Builder
		b.WriteString("//" + sp(r))
		for i, p := range parts {
			if i > 0 {
				b.WriteString(sp(r))
			}
			b.WriteString(p)
		}
		lines = append(lines, b.String())
	}
	names := []string{"id", "x-correlation-id", "limit", "json", "a"}
	types := []string{"string", "int", "[]string", "models.Thing", "map[string]Thing", "file"}
	descs := []string{`"The ID"`, `"with  two spaces"`, `"braces {x} and (y)"`, `"a"`}
	objs := []string{"Thing", "utils.JsonError", "[]Thing", "string"}
	if r.IntN(4) == 0 {
		for _, k := range []string{"@title", "@version", "@description", "@BasePath"} {
			add(k, pick(r, []string{"Some API", "1.0", "/", "Hello there"}))
		}
		return strings.Join(lines, "\n") + "\n"
	}
	if r.IntN(2) == 0 {
		lines = append(lines, "// Handler godoc", "//")
	}
	add("@Summary", pick(r, []string{"Get a thing", "List   things", "x"}))
	for range r.IntN(3) {
		add("@Description", pick(r, []string{"Long text here.", "", "- bullet"}))
	}
	add("@Tags", pick(r, []string{"user", "Userdata", "a,b"}))
	if r.IntN(2) == 0 {
		add("@Accept", "json")
	}
	add("@Produce", pick(r, []string{"application/json", "json,text/event-stream"}))
	for range r.IntN(4) {
		ps := []string{pick(r, names), pick(r, []string{"path", "query", "header", "body"}), pick(r, types), pick(r, []string{"true", "false"}), pick(r, descs)}
		if r.IntN(3) == 0 {
			ps = append(ps, pick(r, []string{"default(10)", "enums(a,b)", "minimum(1)"}))
		}
		add(append([]string{"@Param"}, ps...)...)
	}
	for range 1 + r.IntN(3) {
		add(pick(r, []string{"@Success", "@Failure"}), pick(r, []string{"200", "400", "401,403", "500"}), "{"+pick(r, []string{"object", "array", "string"})+"}", pick(r, objs), pick(r, descs))
	}
	if r.IntN(3) == 0 {
		add("@Security", "ApiKeyAuth")
	}
	add("@Router", pick(r, []string{"/a/{id} [get]", "/things [post]", "/x\t[put]"}))
	return strings.Join(lines, "\n") + "\n"
}

// TestParityWithSwag formats thousands of random annotation blocks with
// both tools and requires identical output. The inputs have no imports, so
// swag's goimports pass is a plain gofmt.
func TestParityWithSwag(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	f := swag.NewFormatter()
	for i := range 3000 {
		var src bytes.Buffer
		src.WriteString("package p\n\n")
		for j := range 1 + r.IntN(3) {
			src.WriteString(block(r))
			if r.IntN(2) == 0 {
				src.WriteString("\n") // floating group
			}
			fmt.Fprintf(&src, "func F%d() {}\n\n", j)
		}
		// Real inputs are gofmt-clean; swag gofmts the whole file anyway.
		in, err := format.Source(src.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		// swag edits its input slice in place, so give it a copy.
		want, err := f.Format("x.go", bytes.Clone(in))
		if err != nil {
			t.Fatalf("case %d: swag: %v\n%s", i, err, in)
		}
		got, err := annotfmt.Source("x.go", in)
		if err != nil {
			t.Fatalf("case %d: slopapi: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("case %d differs\ninput:\n%s\nswag:\n%s\nslopapi:\n%s", i, in, want, got)
		}
	}
}
