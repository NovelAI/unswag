package goswaggerparity

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/novelai/unswag/internal/cli"
)

// TestRequestsAndResponsesMatchGoSwagger generates a go-swagger client and an
// unswag -goswagger-compat client from testdata/compat.json, then runs
// testdata/driver against both. The driver sends every operation with its
// body unset, fully set and set to zero values, and requires the two raw
// requests to be byte-identical; it then serves documented and
// undocumented statuses with well-formed, empty, null, trailing-garbage
// and non-JSON bodies, and requires both clients to succeed or fail alike
// with the same status and decoded payload.
//
// The corpus has one property or operation per rule of go-swagger's field
// rendering (see internal/swagger2/goswagger.go), so a difference names the
// rule that broke.
func TestRequestsAndResponsesMatchGoSwagger(t *testing.T) {
	if testing.Short() {
		t.Skip("generates a go-swagger client")
	}
	gen := "gen"
	if err := os.RemoveAll(gen); err != nil {
		t.Fatal(err)
	}
	spec := filepath.Join("testdata", "compat.json")
	// go-swagger works out the import path of its target, which must exist.
	if err := os.MkdirAll(filepath.Join(gen, "gs"), 0o755); err != nil {
		t.Fatal(err)
	}

	swagger := exec.Command("go", "tool", "swagger", "generate", "client", "-q", "-f", spec, "-t", filepath.Join(gen, "gs"))
	if out, err := swagger.CombinedOutput(); err != nil {
		t.Fatalf("go-swagger: %v\n%s", err, out)
	}
	var stdout, stderr bytes.Buffer
	if code := cli.Run([]string{"client", "-goswagger-compat", "-spec", spec, "-o", filepath.Join(gen, "us")}, &stdout, &stderr); code != 0 {
		t.Fatalf("unswag client: exit %d\n%s%s", code, stdout.String(), stderr.String())
	}
	driver, err := os.ReadFile(filepath.Join("testdata", "driver", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(gen, "driver"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gen, "driver", "main.go"), driver, 0o644); err != nil {
		t.Fatal(err)
	}

	run := exec.Command("go", "run", "./"+gen+"/driver")
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("the clients differ: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), " 0 differences") {
		t.Fatalf("unexpected driver output:\n%s", out)
	}
	t.Logf("%s", bytes.TrimSpace(out))
}
