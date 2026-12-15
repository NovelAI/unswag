package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/novelai/slopapi/internal/clientgen"
	"github.com/novelai/slopapi/internal/jsontree"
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
	openapiOut := fs.String("openapi-out", "", "also write the OpenAPI 3.1 document the client is generated from (a Swagger 2.0 -spec converted, -tags applied) to `file`; error pointers refer to it")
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
	// The document is parsed once; every step below works on the tree.
	// -tags applies first, so later steps see only the operations kept.
	tree, err := jsontree.Parse(data)
	if err != nil {
		return fmt.Errorf("%s: %v", *spec, err)
	}
	if len(tags) > 0 {
		if err := clientgen.KeepTags(tree, tags); err != nil {
			return fmt.Errorf("%s: -tags: %v", *spec, err)
		}
	}
	where := *spec
	if swagger2.IsSwagger2(tree) {
		// Errors from here on name pointers in the OpenAPI 3.1 form.
		if err := swagger2.Upgrade(tree); err != nil {
			return fmt.Errorf("%s: %v", *spec, err)
		}
		where = *spec + " (in its OpenAPI 3.1 form; write it with -openapi-out)"
	}
	if *openapiOut != "" {
		// The document as generated from: converted, and filtered by -tags.
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(tree.Root); err != nil {
			return err
		}
		if err := os.WriteFile(*openapiOut, b.Bytes(), 0o644); err != nil {
			return err
		}
		where = *spec + " (as written to " + *openapiOut + ")"
	}
	if err := clientgen.ValidateTree(tree); err != nil {
		return fmt.Errorf("%s: %v", where, err)
	}
	doc, err := oas.FromTree(tree)
	if err != nil {
		return fmt.Errorf("%s: %v", where, err)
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
