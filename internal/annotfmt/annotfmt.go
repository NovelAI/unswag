// Package annotfmt formats annotation comments with the same layout as
// swag's `swag fmt` (github.com/swaggo/swag, MIT), without touching anything
// else in the file.
//
// Layout: each annotation line becomes "//\t@Key\t<body>". Bodies of @Param,
// @Success, @Failure, @Response and @Header have every run of blanks outside
// "quotes", (parens), {braces} and [brackets] replaced by one tab. All
// annotation lines of one comment group are aligned with
// text/tabwriter.NewWriter(buf, 1, 4, 1, '\t', 0).
//
// A comment group that gofmt treats as a doc comment is then reformatted the
// way gofmt does it (go/doc/comment), so that gofmt never changes the result.
package annotfmt

import (
	"bytes"
	"go/ast"
	"go/doc/comment"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/novelai/slopapi/internal/annot"
)

var tabRun = regexp.MustCompile("\t+")

var splitKeys = map[string]bool{"param": true, "success": true, "failure": true, "response": true, "header": true}

type edit struct {
	start, end int
	text       string
}

// Source formats the annotation comments in src. It returns src unchanged
// (the same slice) when nothing needs formatting.
func Source(filename string, src []byte) ([]byte, error) {
	out, _, err := SourceReport(filename, src)
	return out, err
}

// SourceReport is Source that also returns the line numbers of comment
// groups it left unchanged because they never settled (see below).
func SourceReport(filename string, src []byte) ([]byte, []int, error) {
	if !bytes.Contains(src, []byte("@")) {
		return src, nil, nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}
	tf := fset.File(f.Pos())
	docs := docComments(fset, f, src)
	bodies := funcBodies(f)
	targets := targetGroups(f)
	// Keep the file's line endings: comment text has no \r, so rejoin with
	// what the file uses.
	eol := "\n"
	if bytes.Contains(src, []byte("\r\n")) {
		eol = "\r\n"
	}
	var unsettled []int
	var edits []edit
	for _, cg := range f.Comments {
		if !targets[cg] || insideAny(cg.Pos(), bodies) {
			continue
		}
		// gofmt leaves groups with /* */ comments alone; so does the
		// doc comment step here.
		block := slices.ContainsFunc(cg.List, func(c *ast.Comment) bool { return strings.HasPrefix(c.Text, "/*") })
		lines := make([]string, len(cg.List))
		for i, c := range cg.List {
			lines[i] = c.Text
		}
		// Each step can expose work for the others (gofmt may re-indent a
		// line the aligner then rewrites), so repeat until nothing changes.
		// Some layouts never settle (an indented block after a list belongs
		// to the list in gofmt's model); leave those groups as they are.
		orig := lines
		settled := false
		for range 8 {
			next := align(lines)
			if docs[cg] && !block {
				next = formatDocComment(separate(next))
			}
			// Settled means formatting again changes nothing and gofmt
			// changes nothing. (The aligner alone may still disagree: gofmt
			// unindents a doc comment whose every line is indented.)
			if slices.Equal(next, lines) && (!docs[cg] || block || slices.Equal(formatDocComment(lines), lines)) {
				settled = true
				break
			}
			lines = next
		}
		if !settled {
			lines = orig
			unsettled = append(unsettled, fset.Position(cg.Pos()).Line)
		}
		// Lines after the first keep their indentation (a comment in a
		// grouped type declaration is indented). Doc comments at column 1
		// have none, so a changed line count does not matter there.
		var b strings.Builder
		for i, l := range lines {
			if i > 0 {
				b.WriteString(eol)
				if i < len(cg.List) {
					b.WriteString(indentOf(src, tf.Offset(cg.List[i].Slash)))
				}
			}
			b.WriteString(l)
		}
		text := b.String()
		start, end := tf.Offset(cg.Pos()), tf.Offset(cg.End())
		if string(src[start:end]) != text {
			edits = append(edits, edit{start, end, text})
		}
	}
	if len(edits) == 0 {
		return src, unsettled, nil
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var out bytes.Buffer
	last := 0
	for _, e := range edits {
		out.Write(src[last:e.start])
		out.WriteString(e.text)
		last = e.end
	}
	out.Write(src[last:])
	return out.Bytes(), unsettled, nil
}

// targetGroups returns the comment groups slopapi gen reads: operation
// blocks, the general info block (annot.GeneralGroups), and type comments
// with @name or @Description. Other comments are left alone, even when they
// contain "@" words.
func targetGroups(f *ast.File) map[*ast.CommentGroup]bool {
	out := map[*ast.CommentGroup]bool{}
	general, _ := annot.GeneralGroups(f)
	for _, cg := range general {
		out[cg] = true
	}
	typeDocs := annot.TypeComments(f)
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			k, _, ok := annot.SplitLine(c.Text)
			if ok && (strings.EqualFold(k, "router") ||
				typeDocs[cg] && (strings.EqualFold(k, "name") || strings.EqualFold(k, "description"))) {
				out[cg] = true
			}
		}
	}
	return out
}

// indentOf returns the spaces and tabs before offset on its line.
func indentOf(src []byte, offset int) string {
	i := offset
	for i > 0 && (src[i-1] == ' ' || src[i-1] == '\t') {
		i--
	}
	return string(src[i:offset])
}

func funcBodies(f *ast.File) [][2]token.Pos {
	var out [][2]token.Pos
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
			out = append(out, [2]token.Pos{fd.Body.Lbrace, fd.Body.Rbrace})
		}
	}
	return out
}

func insideAny(p token.Pos, ranges [][2]token.Pos) bool {
	for _, r := range ranges {
		if p > r[0] && p < r[1] {
			return true
		}
	}
	return false
}

// docComments returns the comment groups that go/printer reformats as doc
// comments: unindented groups whose last line is directly followed by a
// declaration (or the package clause) starting at column 1.
func docComments(fset *token.FileSet, f *ast.File, src []byte) map[*ast.CommentGroup]bool {
	out := map[*ast.CommentGroup]bool{}
	tf := fset.File(f.Pos())
	check := func(cg *ast.CommentGroup, next token.Pos) {
		if cg == nil || fset.Position(cg.Pos()).Column != 1 {
			return
		}
		end := tf.Offset(cg.End())
		// The group ends at a newline (LF or CRLF) directly before next.
		nl := 0
		if end < len(src) && src[end] == '\n' {
			nl = 1
		} else if end+1 < len(src) && src[end] == '\r' && src[end+1] == '\n' {
			nl = 2
		}
		if nl > 0 && tf.Offset(next) == end+nl {
			out[cg] = true
		}
	}
	check(f.Doc, f.Package)
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			check(d.Doc, d.Pos())
		case *ast.FuncDecl:
			check(d.Doc, d.Pos())
		}
	}
	return out
}

// align applies swag's layout to the annotation lines of a comment group
// and returns all of the group's lines.
func align(in []string) []string {
	lines := slices.Clone(in)
	var idx []int
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 1, 4, 1, '\t', 0)
	for i, c := range in {
		key, body, ok := annot.SplitLine(c)
		if !ok || strings.ContainsAny(c, "\f\v\r") {
			// tabwriter treats \f and \v as line breaks; leave such lines alone.
			continue
		}
		line := "//\t@" + key
		if body != "" {
			if splitKeys[strings.ToLower(key)] {
				body = strings.Join(annot.Fields(body), "\t")
			} else {
				// A tab inside the body is a tabwriter cell boundary (swag
				// output has `@Router /path\t[get]`). Padding added by the
				// previous run arrives as a run of tabs; collapse it so the
				// cells, and therefore the output, stay the same.
				body = tabRun.ReplaceAllString(body, "\t")
			}
			line += "\t" + body
		}
		w.Write([]byte(line + "\n"))
		idx = append(idx, i)
	}
	w.Flush()
	out := strings.Split(buf.String(), "\n")
	for n, i := range idx {
		lines[i] = strings.TrimRight(out[n], " \t")
	}
	return lines
}

// separate puts a blank comment line between annotation lines and adjacent
// text, so each run of annotations is its own code block in gofmt's doc
// comment model. gofmt adds these lines itself after a paragraph; doing it
// here also covers text that gofmt would otherwise read as a list and then
// fold the annotations into.
func separate(lines []string) []string {
	out := make([]string, 0, len(lines)+2)
	isAnnot := func(l string) bool { _, _, ok := annot.SplitLine(l); return ok }
	isBlank := func(l string) bool { return strings.TrimSpace(strings.TrimPrefix(l, "//")) == "" }
	for i, l := range lines {
		if i > 0 && !isBlank(l) && !isBlank(lines[i-1]) && isAnnot(l) != isAnnot(lines[i-1]) {
			out = append(out, "//")
		}
		out = append(out, l)
	}
	return out
}

// formatDocComment mirrors go/printer's formatDocComment (Go 1.19+) for "//"
// comments: it parses the text with go/doc/comment and prints it back.
func formatDocComment(list []string) []string {
	var b strings.Builder
	var directives []string
	for _, c := range list {
		after := strings.TrimPrefix(c, "//")
		if isDirective(after) {
			directives = append(directives, c)
			continue
		}
		b.WriteString(strings.TrimPrefix(after, " "))
		b.WriteString("\n")
	}
	text := b.String()
	if text == "" {
		return list
	}
	var p comment.Parser
	var pr comment.Printer
	text = string(pr.Comment(p.Parse(text)))
	var out []string
	for text != "" {
		var line string
		line, text, _ = strings.Cut(text, "\n")
		switch {
		case line == "":
			line = "//"
		case strings.HasPrefix(line, "\t"):
			line = "//" + line
		default:
			line = "// " + line
		}
		out = append(out, line)
	}
	if len(directives) > 0 {
		out = append(out, "//")
		out = append(out, directives...)
	}
	return out
}

// isDirective is go/printer's isDirective: "//line ", "//extern ",
// "//export ", or "//[a-z0-9]+:[a-z0-9]".
func isDirective(c string) bool {
	if strings.HasPrefix(c, "line ") || strings.HasPrefix(c, "extern ") || strings.HasPrefix(c, "export ") {
		return true
	}
	colon := strings.Index(c, ":")
	if colon <= 0 || colon+1 >= len(c) {
		return false
	}
	for i := 0; i <= colon+1; i++ {
		if i == colon {
			continue
		}
		b := c[i]
		if !('a' <= b && b <= 'z' || '0' <= b && b <= '9') {
			return false
		}
	}
	return true
}
