package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/novelai/slopapi/internal/clientgen"
	"github.com/novelai/slopapi/internal/oas"
	"github.com/novelai/slopapi/internal/swagger2"
)

func runClient(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("client", flag.ContinueOnError)
	fs.SetOutput(stderr)
	spec := fs.String("spec", "docs/openapi.json", "OpenAPI 3.1 `file` produced by slopapi gen, or a Swagger 2.0 file")
	out := fs.String("o", "", "output `directory` (required)")
	pkg := fs.String("package", "", "Go package name (default: base name of -o)")
	timings := fs.Bool("timings", false, "print per-phase timings to stderr")
	cpuprofile := fs.String("cpuprofile", "", "write a CPU profile to `file`")
	var tags listFlag
	fs.Var(&tags, "tags", "comma-separated `tags`: generate only the operations with one of them, and the schemas they use")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" || fs.NArg() > 0 {
		fs.Usage()
		return exitError(2)
	}
	stop, err := startProfile(*cpuprofile)
	if err != nil {
		return err
	}
	defer stop()
	t := newTimer(stderr, *timings)
	t0 := time.Now()
	data, err := os.ReadFile(*spec)
	if err != nil {
		return err
	}
	where := *spec
	// -tags applies first, so a large document is converted and checked
	// only for the operations kept.
	if len(tags) > 0 {
		if data, err = clientgen.KeepTags(data, tags); err != nil {
			return fmt.Errorf("%s: %v", *spec, err)
		}
	}
	if swagger2.IsSwagger2(data) {
		// Errors from here on name pointers in the OpenAPI 3.1 form.
		if data, err = swagger2.Upgrade(data); err != nil {
			return fmt.Errorf("%s: %v", *spec, err)
		}
		where = *spec + " (in its OpenAPI 3.1 form)"
	}
	if err := clientgen.Validate(data); err != nil {
		return fmt.Errorf("%s: %v", where, err)
	}
	doc, err := oas.Decode(data)
	if err != nil {
		return fmt.Errorf("%s: %v", *spec, err)
	}
	t.phase("decode", time.Since(t0))
	name, err := pkgName(*pkg, *out)
	if err != nil {
		return err
	}
	t0 = time.Now()
	files, err := clientgen.Generate(doc, name)
	if err != nil {
		return err
	}
	t.phase("generate", time.Since(t0))
	t0 = time.Now()
	for _, n := range oas.SortedKeys(files) {
		if err := writeIfChanged(filepath.Join(*out, n), files[n]); err != nil {
			return err
		}
	}
	t.phase("write", time.Since(t0))
	t.total()
	return nil
}
