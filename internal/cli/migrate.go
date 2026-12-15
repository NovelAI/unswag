package cli

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/novelai/slopapi/internal/gen"
	"github.com/novelai/slopapi/internal/migrate"
)

func runMigrate(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "swag" {
		fmt.Fprintln(stderr, "usage: slopapi migrate swag [-d dir] [-dirs dirs] [-n] [-compare swagger.json] [-exclude-tags tags] [-collection-format format]")
		return exitError(2)
	}
	fs := flag.NewFlagSet("migrate swag", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("d", ".", "module `directory` to migrate")
	dry := fs.Bool("n", false, "print the changes without writing files")
	compare := fs.String("compare", "", "swag-generated Swagger 2.0 JSON `file` to compare the new spec against")
	format := fs.String("collection-format", "", "swag's collection `format` for query arrays that set none, if swag init ran with --collectionFormat (default: @query.collection.format, else csv)")
	var exclude, more listFlag
	fs.Var(&exclude, "exclude-tags", "comma-separated `tags` to leave out, as for gen")
	fs.Var(&more, "dirs", "comma-separated `directories` to migrate and scan besides -d, as for gen")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	files, err := goFilesUnder(append([]string{*dir}, more...))
	if err != nil {
		return err
	}
	opts := migrate.Options{QueryArrayFormat: *format}
	if opts.QueryArrayFormat == "" {
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			if v := migrate.QueryArrayFormat(src); v != "" {
				opts.QueryArrayFormat = v
				break
			}
		}
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if generated(src) {
			continue
		}
		out, changes, err := migrate.Source(f, src, opts)
		if err != nil {
			return err
		}
		rel := f
		if r, err := filepath.Rel(*dir, f); err == nil {
			rel = r
		}
		for _, c := range changes {
			fmt.Fprintf(stdout, "%s:%d: %s\n", rel, c.Line, c.Msg)
		}
		if !*dry && !bytes.Equal(out, src) {
			if err := os.WriteFile(f, out, 0o644); err != nil {
				return err
			}
		}
	}
	if *dry {
		return nil
	}
	res, err := gen.Generate(gen.Config{Dir: *dir, Dirs: more, ExcludeTags: exclude})
	if err != nil {
		fmt.Fprintln(stderr, "slopapi gen still reports these problems; fix them by hand:")
		printErr(stderr, err)
		return exitError(1)
	}
	if *compare == "" {
		return nil
	}
	old, err := os.ReadFile(*compare)
	if err != nil {
		return err
	}
	diffs, err := migrate.Compare(old, res.Doc)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "\n%d difference(s) from %s:\n", len(diffs), *compare)
	for _, d := range diffs {
		fmt.Fprintln(stdout, "  "+d)
	}
	return nil
}
