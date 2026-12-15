package cli

import (
	"bytes"
	"flag"
	"fmt"
	"github.com/novelai/slopapi/internal/modload"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/novelai/slopapi/internal/annotfmt"
)

var generatedMarker = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

// generated reports whether src is a generated file: by Go's convention,
// a "// Code generated ... DO NOT EDIT." line before the package clause.
func generated(src []byte) bool {
	for line := range strings.SplitSeq(string(src), "\n") {
		line = strings.TrimRight(line, "\r")
		if generatedMarker.MatchString(line) {
			return true
		}
		if strings.HasPrefix(line, "package ") {
			return false
		}
	}
	return false
}

func runFmt(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("fmt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	list := fs.Bool("l", false, "list files whose formatting differs; do not write")
	check := fs.Bool("check", false, "like -l, and exit with status 1 if any file differs")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: slopapi fmt [-l] [-check] [path ...]\n\nFormats annotation comments in place. Paths default to \".\"; directories are walked recursively.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	// gofmt's doc-comment rules belong to a Go version; a module newer than
	// this build is refused rather than formatted differently from gofmt.
	for _, p := range paths {
		dir := p
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			dir = filepath.Dir(p)
		}
		if err := modload.CheckGoVersion(dir); err != nil {
			return err
		}
	}
	files, err := goFilesUnder(paths)
	if err != nil {
		return err
	}
	changed := make([]bool, len(files))
	errs := make([]error, len(files))
	unsettled := make([][]int, len(files))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	for i, f := range files {
		sem <- struct{}{} // at most 32 goroutines at a time
		wg.Go(func() {
			defer func() { <-sem }()
			src, err := os.ReadFile(f)
			if err != nil {
				errs[i] = err
				return
			}
			if generated(src) {
				return
			}
			out, lines, err := annotfmt.SourceReport(f, src)
			unsettled[i] = lines
			if err != nil {
				errs[i] = err
				return
			}
			if bytes.Equal(out, src) {
				return
			}
			changed[i] = true
			if !*list && !*check {
				errs[i] = os.WriteFile(f, out, 0o644)
			}
		})
	}
	wg.Wait()
	any, failed := false, false
	for i, f := range files {
		if errs[i] != nil {
			// Report every file's error, then fail.
			fmt.Fprintf(stderr, "slopapi: %v\n", errs[i])
			failed = true
			continue
		}
		for _, line := range unsettled[i] {
			fmt.Fprintf(stderr, "%s:%d: comment left unformatted: gofmt's doc comment rules and the swag layout do not agree on it\n", f, line)
		}
		if changed[i] {
			any = true
			if *list || *check {
				fmt.Fprintln(stdout, f)
			}
		}
	}
	if failed || *check && any {
		return exitError(1)
	}
	return nil
}

func goFilesUnder(paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			out = append(out, p)
			continue
		}
		// Every .go file, test files included, skipping vendor, testdata,
		// hidden and underscore directories and nested modules.
		err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if path == p {
					return nil
				}
				if name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
					return filepath.SkipDir
				}
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(name, ".go") && !strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "_") {
				out = append(out, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	// Overlapping arguments (-d . -dirs handlers) name a file once; the
	// first spelling is kept, as gofmt -l prints paths as given.
	seen := map[string]bool{}
	out = slices.DeleteFunc(out, func(f string) bool {
		abs, err := filepath.Abs(f)
		if err != nil {
			abs = f
		}
		if seen[abs] {
			return true
		}
		seen[abs] = true
		return false
	})
	sort.Strings(out)
	return out, nil
}
