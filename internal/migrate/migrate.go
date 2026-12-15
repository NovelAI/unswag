// Package migrate rewrites swag annotations into slopapi's strict grammar and
// compares a generated document with a swag-produced Swagger 2.0 spec.
package migrate

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strings"

	"github.com/novelai/slopapi/internal/annot"
	"github.com/novelai/slopapi/internal/annotfmt"
)

// Change describes one rewritten line.
type Change struct {
	Line int
	Msg  string // "@Produces -> @Produce", "removed @Body (repeats an @Accept)"
}

// Options controls a migration.
type Options struct {
	// QueryArrayFormat is swag's collection format for a query array that
	// sets none: csv (swag's default), multi, or what @query.collection.format
	// or swag init --collectionFormat set. A query array without
	// collectionFormat gets this one written out, unless it is multi, which
	// is slopapi's default.
	QueryArrayFormat string
}

// QueryArrayFormat returns the value of a @query.collection.format line in
// src, or "".
func QueryArrayFormat(src []byte) string {
	if m := queryFormat.FindSubmatch(src); m != nil {
		return strings.ToLower(string(m[1]))
	}
	return ""
}

var queryFormat = regexp.MustCompile(`(?mi)^[ \t]*//[ \t]*@query\.collection\.format[ \t]+(\w+)`)

// Source rewrites the annotation keys in src and formats the result. It
// returns the new source and the changes made.
func Source(filename string, src []byte, opts Options) ([]byte, []Change, error) {
	if opts.QueryArrayFormat == "" {
		opts.QueryArrayFormat = "csv"
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}
	// swag reads //@Key without a space; slopapi requires "// @Key". Add
	// the space first, then parse again so the lines are seen as annotations.
	var changes []Change
	if fixed, ch := addSpaces(fset, f, src); len(ch) > 0 {
		changes = ch
		src = fixed
		fset = token.NewFileSet()
		if f, err = parser.ParseFile(fset, filename, src, parser.ParseComments|parser.SkipObjectResolution); err != nil {
			return nil, nil, err
		}
	}
	tf := fset.File(f.Pos())
	type edit struct {
		start, end int
		text       string
	}
	var edits []edit
	generalGroups, _ := annot.GeneralGroups(f)
	for _, cg := range f.Comments {
		lines := annot.Lines(fset, cg)
		general := slices.Contains(generalGroups, cg)
		if !general && annot.Classify(lines) != annot.KindOperation {
			continue
		}
		// Media types are compared after alias expansion: json and
		// application/json are the same type.
		accepts := map[string]bool{}
		covered := func(body string) bool {
			list, bad := annot.MimeList(body)
			return bad == "" && len(list) > 0 && !slices.ContainsFunc(list, func(m string) bool { return !accepts[m] })
		}
		addAccepts := func(body string) {
			list, _ := annot.MimeList(body)
			for _, m := range list {
				accepts[m] = true
			}
		}
		for _, l := range lines {
			if c, ok := annot.Canonical(l.Key, general); ok && c == "Accept" && !strings.EqualFold(l.Key, "body") {
				addAccepts(l.Body)
			}
		}
		// swag's empty @Security resets the list built so far, and later
		// lines add to it. slopapi reads the lines as one set, so the lines
		// swag discards are removed, and the empty line is kept only when
		// nothing follows it (the operation then needs no credentials).
		dropSecurity := map[int]string{}
		if !general {
			lastEmpty := -1
			for i, c := range cg.List {
				if k, b, ok := annot.SplitLine(c.Text); ok && strings.EqualFold(k, "Security") && strings.TrimSpace(b) == "" {
					lastEmpty = i
				}
			}
			for i, c := range cg.List {
				k, _, ok := annot.SplitLine(c.Text)
				if !ok || !strings.EqualFold(k, "Security") || lastEmpty < 0 {
					continue
				}
				switch {
				case i < lastEmpty:
					dropSecurity[i] = "removed @Security: a later empty @Security discards it in swag"
				case i > lastEmpty:
					dropSecurity[lastEmpty] = "removed an empty @Security: swag adds the later @Security lines to the empty list"
				}
			}
		}
		for ci, c := range cg.List {
			key, body, ok := annot.SplitLine(c.Text)
			if !ok {
				continue
			}
			line := fset.Position(c.Slash).Line
			start, end := tf.Offset(c.Slash), tf.Offset(c.End())
			remove := func(msg string) {
				// Drop the line and one newline: the following one or, at
				// the end of the file, the preceding one.
				s, e := start, end
				switch {
				case e < len(src) && src[e] == '\n':
					e++
				case e+1 < len(src) && src[e] == '\r' && src[e+1] == '\n':
					e += 2
				case s > 1 && src[s-2] == '\r' && src[s-1] == '\n':
					s -= 2
				case s > 0 && src[s-1] == '\n':
					s--
				}
				edits = append(edits, edit{s, e, ""})
				changes = append(changes, Change{line, msg})
			}
			if general && strings.EqualFold(key, "query.collection.format") {
				remove("removed @query.collection.format (written on each query array instead)")
				continue
			}
			if msg, ok := dropSecurity[ci]; ok {
				remove(msg)
				continue
			}
			canon, ok := annot.Canonical(key, general)
			if !ok {
				continue
			}
			if !general && strings.EqualFold(key, "body") && covered(body) {
				remove("removed @" + key + " (repeats an @Accept)")
				continue
			}
			if !general && strings.EqualFold(key, "body") {
				addAccepts(body)
			}
			text := c.Text
			var msgs []string
			if canon != key {
				at := strings.Index(text, "@"+key)
				text = text[:at] + "@" + canon + text[at+1+len(key):]
				msgs = append(msgs, "@"+key+" -> @"+canon)
			}
			switch canon {
			case "Success", "Failure", "Response":
				// 204, 205 and 304 have no body; swag accepts a type there
				// ({string} string), slopapi does not.
				// A line that lists such a status beside others
				// (200,204 {object} X) is split in two.
				f := annot.Fields(body)
				var bodiless, others []string
				if len(f) >= 2 && strings.HasPrefix(f[1], "{") {
					for _, code := range strings.Split(f[0], ",") {
						if code == "204" || code == "205" || code == "304" {
							bodiless = append(bodiless, code)
						} else {
							others = append(others, code)
						}
					}
				}
				if len(bodiless) > 0 {
					drop := 2
					if len(f) > 2 && !strings.HasPrefix(f[2], `"`) {
						drop = 3 // the type after {object}, or swag's repeated primitive
					}
					codes := strings.Join(bodiless, ",")
					bodyAt := strings.Index(text, "@") + 1 + len(canon)
					untyped := text[:bodyAt] + " " + strings.Join(append([]string{codes}, f[drop:]...), " ")
					if len(others) > 0 {
						typed := text[:bodyAt] + " " + strings.Join(append([]string{strings.Join(others, ",")}, f[1:]...), " ")
						text = typed + "\n" + untyped
					} else {
						text = untyped
					}
					msgs = append(msgs, fmt.Sprintf("dropped the type of a %s response, which has no body", codes))
				}
			case "Param":
				// swag matches attribute names in any case: Enums(a,b). Each
				// field is found from the end of the previous one, so text
				// inside the description or another attribute is not changed.
				// The body starts after the key; it was trimmed, so find it.
				keyEnd := strings.Index(text, "@") + 1 + len(canon)
				cursor := keyEnd + strings.Index(text[keyEnd:], body)
				fields := annot.Fields(body)
				hasFormat := false
				for fi, field := range fields {
					at := strings.Index(text[cursor:], field)
					if at < 0 {
						break
					}
					at += cursor
					cursor = at + len(field)
					// swag reads required and optional as true and false.
					if fi == 3 && (strings.EqualFold(field, "required") || strings.EqualFold(field, "optional")) {
						word := map[bool]string{true: "true", false: "false"}[strings.EqualFold(field, "required")]
						text = text[:at] + word + text[at+len(field):]
						cursor += len(word) - len(field)
						msgs = append(msgs, field+" -> "+word)
						continue
					}
					name, _, ok := strings.Cut(field, "(")
					if !ok || strings.HasPrefix(field, `"`) {
						continue
					}
					a, ok := annot.CanonicalAttr(name)
					hasFormat = hasFormat || a == "collectionFormat"
					if ok && a != name {
						text = text[:at] + a + text[at+len(name):]
						cursor += len(a) - len(name)
						msgs = append(msgs, name+"(...) -> "+a+"(...)")
					}
				}
				// swag documents a query array as comma-separated unless
				// collectionFormat says otherwise; OpenAPI 3.1 repeats the
				// parameter. collectionFormat(csv) keeps swag's format.
				// swag gives formData arrays the same format; a file array
				// has none.
				if f := opts.QueryArrayFormat; len(fields) >= 3 && (fields[1] == "query" || fields[1] == "formData") && strings.HasPrefix(fields[2], "[]") && !slices.Contains([]string{"[]file", "[]byte", "[]uint8"}, fields[2]) && !hasFormat && f != "multi" {
					text = strings.TrimRight(text, " \t") + " collectionFormat(" + f + ")"
					msgs = append(msgs, "added collectionFormat("+f+"), swag's format for an array without one")
				}
			case "Security":
				// swag's "A || B" means either; slopapi writes one
				// @Security line per alternative.
				if parts := strings.Split(body, "||"); len(parts) > 1 {
					prefix := text[:strings.Index(text, "@")]
					var out []string
					for _, part := range parts {
						out = append(out, prefix+"@Security "+strings.TrimSpace(part))
					}
					text = strings.Join(out, "\n")
					msgs = append(msgs, "@Security ... || ... -> one @Security line per alternative")
				}
			}
			if len(msgs) == 0 {
				continue
			}
			edits = append(edits, edit{start, end, text})
			for _, m := range msgs {
				changes = append(changes, Change{line, m})
			}
		}
	}
	out := src
	if len(edits) > 0 {
		// Edits of one line are applied right to left; addSpaces ran before.
		slices.SortFunc(edits, func(a, b edit) int { return b.start - a.start })
		out = bytes.Clone(src)
		for _, e := range edits {
			out = append(out[:e.start:e.start], append([]byte(e.text), out[e.end:]...)...)
		}
	}
	if len(changes) == 0 {
		return src, nil, nil // nothing to rewrite; leave the file as it is
	}
	formatted, err := annotfmt.Source(filename, out)
	if err != nil {
		return nil, nil, err
	}
	return formatted, changes, nil
}

// addSpaces rewrites //@Key comment lines whose key slopapi knows to
// "// @Key".
func addSpaces(fset *token.FileSet, f *ast.File, src []byte) ([]byte, []Change) {
	var at []int
	var changes []Change
	for _, cg := range f.Comments {
		for _, l := range annot.NoSpaceLines(fset, cg) {
			at = append(at, l.Pos.Offset) // the @
			changes = append(changes, Change{l.Pos.Line, "//@" + l.Key + " -> // @" + l.Key})
		}
	}
	if len(at) == 0 {
		return src, nil
	}
	out := make([]byte, 0, len(src)+len(at))
	prev := 0
	for _, o := range at {
		out = append(append(out, src[prev:o]...), ' ')
		prev = o
	}
	return append(out, src[prev:]...), changes
}
