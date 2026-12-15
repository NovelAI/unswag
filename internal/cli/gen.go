package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/novelai/unswag/internal/gen"
	"github.com/novelai/unswag/internal/oas"
	"github.com/novelai/unswag/internal/render"
	"github.com/novelai/unswag/internal/swagger2"
)

func runGen(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("gen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("d", ".", "module `directory` to scan for annotations")
	out := fs.String("o", "docs", "output `directory`")
	pkg := fs.String("package", "", "package name of the generated docs.go (default: base name of -o)")
	specOnly := fs.Bool("spec-only", false, "write only openapi.json (and swagger.json with -swagger2)")
	swagger := fs.Bool("swagger2", false, "also write swagger.json, the Swagger 2.0 form of the document, for tools such as go-swagger")
	var exclude, more listFlag
	fs.Var(&more, "dirs", "comma-separated `directories` to scan besides -d, such as a shared handlers package when -d is one service's directory")
	fs.Var(&exclude, "exclude-tags", "comma-separated `tags`; operations with any of them are left out")
	timings := fs.Bool("timings", false, "print per-phase timings to stderr")
	cpuprofile := fs.String("cpuprofile", "", "write a CPU profile to `file`")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("gen: unexpected arguments %v", fs.Args())
	}
	stop, err := startProfile(*cpuprofile)
	if err != nil {
		return err
	}
	defer stop()

	t := newTimer(stderr, *timings)
	res, err := gen.Generate(gen.Config{Dir: *dir, Dirs: more, ExcludeTags: exclude, Timing: t.phase})
	if err != nil {
		return err
	}
	if res.Operations == 0 {
		fmt.Fprintf(stderr, "unswag: warning: no operations found under %s (use -dirs for handlers outside it)\n", *dir)
	}
	t0 := time.Now()
	spec, err := oas.Encode(res.Doc)
	if err != nil {
		return err
	}
	files := map[string][]byte{"openapi.json": spec}
	if *swagger {
		v2, err := swagger2.Convert(res.Doc)
		if err != nil {
			return fmt.Errorf("swagger.json: %w", err)
		}
		files["swagger.json"] = v2
	}
	t.phase("encode", time.Since(t0))
	if !*specOnly {
		t0 = time.Now()
		name, err := pkgName(*pkg, *out)
		if err != nil {
			return err
		}
		src, err := render.DocsGo(name, *swagger)
		if err != nil {
			return err
		}
		files["docs.go"] = src
		t.phase("docs.go", time.Since(t0))
		// Earlier versions wrote the page and its assets; docs.go now
		// renders them at run time from openapi.json.
		for _, old := range []string{"index.html", "app.js", "style.css"} {
			if _, err := os.Stat(filepath.Join(*out, old)); err == nil {
				fmt.Fprintf(stderr, "unswag: note: %s is no longer generated (the page is rendered at run time); delete it\n", filepath.Join(*out, old))
			}
		}
	}
	t0 = time.Now()
	for _, n := range oas.SortedKeys(files) {
		if err := writeIfChanged(filepath.Join(*out, n), files[n]); err != nil {
			return err
		}
	}
	t.phase("write", time.Since(t0))
	if *timings && res.GoCommands > 0 {
		fmt.Fprintf(stderr, "go command run %d time(s) (go list fallback or go env GOROOT)\n", res.GoCommands)
	}
	t.total()
	return nil
}
