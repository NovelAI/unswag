package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/novelai/unswag/apidocs"
	"github.com/novelai/unswag/internal/oas"
	"github.com/novelai/unswag/internal/render"
	"go/format"
	"io/fs"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

var update = flag.Bool("update", false, "rewrite golden files")

const projects = "../../testdata/projects"

// copyProject copies testdata/projects/<name> (without its want directory)
// into a temporary directory and returns the copy's path.
func copyProject(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join(projects, name)
	dst := filepath.Join(t.TempDir(), name)
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "want" {
			return filepath.SkipDir
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

// unswag runs the CLI in-process and returns stdout, stderr and the exit
// code.
func unswag(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr)
	return stdout.String(), stderr.String(), code
}

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, code := unswag(t, args...)
	if code != 0 {
		t.Fatalf("unswag %s: exit %d\n%s%s", strings.Join(args, " "), code, stdout, stderr)
	}
	return stdout + stderr
}

// golden compares got with testdata/projects/<project>/want/<name>, or
// rewrites the file with -update.
func golden(t *testing.T, project, name string, got []byte) {
	t.Helper()
	path := filepath.Join(projects, project, "want", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the golden file; run go test -update and review the diff\n%s", name, firstDiff(want, got))
	}
}

func firstDiff(want, got []byte) string {
	wl, gl := strings.Split(string(want), "\n"), strings.Split(string(got), "\n")
	for i := 0; i < len(wl) || i < len(gl); i++ {
		var w, g string
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if w != g {
			return "line " + strconv.Itoa(i+1) + ":\n  want: " + w + "\n  got:  " + g
		}
	}
	return ""
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// validateSwagger2 validates a document against the Swagger 2.0 JSON
// schema (vendored from github.com/go-openapi/spec, Apache 2.0).
func validateSwagger2(t *testing.T, spec []byte) {
	t.Helper()
	c := jsonschema.NewCompiler()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(read(t, filepath.Join("testdata", "swagger20-schema.json"))))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.AddResource("http://swagger.io/v2/schema.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("http://swagger.io/v2/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("not a valid Swagger 2.0 document: %v", err)
	}
}

// validateOAS checks a document against the official OpenAPI 3.1 schema,
// including the OAS schema dialect for every schema object.
func validateOAS(t *testing.T, spec []byte) {
	t.Helper()
	c := jsonschema.NewCompiler()
	for _, f := range []string{"oas31-schema.json", "oas31-schema-base.json", "oas31-dialect-base.json", "oas31-meta-base.json"} {
		var doc any
		if err := json.Unmarshal(read(t, filepath.Join("testdata", f)), &doc); err != nil {
			t.Fatal(err)
		}
		id := doc.(map[string]any)["$id"].(string)
		if err := c.AddResource(id, doc); err != nil {
			t.Fatal(err)
		}
	}
	sch, err := c.Compile("https://spec.openapis.org/oas/3.1/schema-base/2022-10-07")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("not a valid OpenAPI 3.1 document: %v", err)
	}
}

// gofmtClean fails if gofmt would change b.
func gofmtClean(t *testing.T, name string, b []byte) {
	t.Helper()
	f, err := format.Source(b)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if !bytes.Equal(f, b) {
		t.Errorf("%s is not gofmt-clean:\n%s", name, firstDiff(f, b))
	}
}

// compileClient generates a client for spec and compiles it, so that every
// document unswag gen writes is also checked against the client generator.
func compileClient(t *testing.T, spec string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/compiled\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "client", "-spec", spec, "-o", filepath.Join(dir, "apiclient"))
	if testing.Short() {
		return
	}
	cmd := exec.Command("go", "vet", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("client for %s does not compile: %v\n%s", spec, err, out)
	}
}

// goTest runs `go test` in a generated module.
func goTest(t *testing.T, dir string, pkgs ...string) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping go test of generated code in -short mode")
	}
	cmd := exec.Command("go", append([]string{"test", "-count=1"}, pkgs...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go test in %s: %v\n%s", dir, err, out)
	}
}

// TestPetstore is the dense end-to-end test: it generates the spec, docs and
// client for a realistic module, checks them against golden files and the
// OpenAPI 3.1 schema, then compiles everything and runs the module's own test,
// which calls every operation through the generated client against the real
// handlers and fetches the generated docs.
func TestPetstore(t *testing.T) {
	dir := copyProject(t, "petstore")
	// Without GOROOT, any standard-library lookup would run `go env GOROOT`,
	// which the "go command run" check below catches.
	t.Setenv("GOROOT", "")
	docs := filepath.Join(dir, "api", "docs")
	client := filepath.Join(dir, "client", "petclient")

	out := mustRun(t, "gen", "-d", dir, "-o", docs, "-exclude-tags", "internal", "-timings", "-swagger2")
	if strings.Contains(out, "go command run") {
		t.Errorf("gen ran the go command:\n%s", out)
	}
	mustRun(t, "client", "-spec", filepath.Join(docs, "openapi.json"), "-o", client)

	spec := read(t, filepath.Join(docs, "openapi.json"))
	validateOAS(t, spec)
	for _, f := range []string{"openapi.json", "docs.go", "swagger.json"} {
		golden(t, "petstore", "docs/"+f, read(t, filepath.Join(docs, f)))
	}
	validateSwagger2(t, read(t, filepath.Join(docs, "swagger.json")))
	// The page docs.go renders at run time.
	doc, err := oas.Decode(spec)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "petstore", "docs/index.html", render.Page(doc))
	for _, f := range []string{"client.go", "models.go", "operations.go"} {
		b := read(t, filepath.Join(client, f))
		golden(t, "petstore", "client/"+f, b)
		gofmtClean(t, f, b)
	}

	// Output does not depend on scheduling.
	prev := runtime.GOMAXPROCS(1)
	again := filepath.Join(t.TempDir(), "docs")
	mustRun(t, "gen", "-d", dir, "-o", again, "-package", "docs", "-exclude-tags", "internal", "-swagger2")
	runtime.GOMAXPROCS(prev)
	for _, f := range []string{"openapi.json", "swagger.json", "docs.go"} {
		if !bytes.Equal(read(t, filepath.Join(docs, f)), read(t, filepath.Join(again, f))) {
			t.Errorf("%s differs between GOMAXPROCS=%d and GOMAXPROCS=1", f, prev)
		}
	}

	// Without -exclude-tags the internal operation is documented.
	all := filepath.Join(t.TempDir(), "docs")
	mustRun(t, "gen", "-d", dir, "-o", all, "-spec-only")
	if !bytes.Contains(read(t, filepath.Join(all, "openapi.json")), []byte(`"/internal/stats"`)) {
		t.Error("internal operation missing without -exclude-tags")
	}

	// The fixture is formatted; fmt -check agrees.
	if stdout, _, code := unswag(t, "fmt", "-check", dir); code != 0 {
		t.Errorf("fmt -check on the fixture: exit %d\n%s", code, stdout)
	}

	useThisUnswag(t, dir)
	goTest(t, dir, "./...")
}

// useThisUnswag makes the module in dir build the generated docs.go against
// this checkout of unswag, for its apidocs package.
func useThisUnswag(t *testing.T, dir string) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "go.mod"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "\nrequire github.com/novelai/unswag v0.0.0\n\nreplace github.com/novelai/unswag => %s\n", root); err != nil {
		t.Fatal(err)
	}
}

// TestDiagnostics checks that one run reports every kind of annotation
// mistake, each with its position.
func TestDiagnostics(t *testing.T) {
	dir := copyProject(t, "errors")
	stdout, stderr, code := unswag(t, "gen", "-d", dir, "-o", filepath.Join(dir, "docs"))
	if code != 1 || stdout != "" {
		t.Fatalf("exit %d, stdout %q", code, stdout)
	}
	golden(t, "errors", "stderr.txt", []byte(strings.ReplaceAll(stderr, dir+string(filepath.Separator), "")))
	if _, err := os.Stat(filepath.Join(dir, "docs")); err == nil {
		t.Error("gen wrote output despite errors")
	}
}

// TestModuleLocations resolves types through a go.work workspace, a go.work
// replace, the module cache and vendor/, without starting the go command,
// and names colliding schemas by import path.
func TestModuleLocations(t *testing.T) {
	ws := copyProject(t, "workspace")
	t.Setenv("GOWORK", "")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOROOT", "")
	t.Setenv("GOMODCACHE", filepath.Join(ws, "modcache"))
	out := mustRun(t, "gen", "-d", filepath.Join(ws, "svc"), "-o", filepath.Join(ws, "docs"), "-spec-only", "-timings", "-swagger2")
	if strings.Contains(out, "go command run") {
		t.Errorf("workspace: go command run:\n%s", out)
	}
	spec := read(t, filepath.Join(ws, "docs", "openapi.json"))
	validateOAS(t, spec)
	validateSwagger2(t, read(t, filepath.Join(ws, "docs", "swagger.json")))
	golden(t, "workspace", "openapi.json", spec)
	compileClient(t, filepath.Join(ws, "docs", "openapi.json"))

	v := copyProject(t, "vendored")
	out = mustRun(t, "gen", "-d", v, "-o", filepath.Join(v, "docs"), "-spec-only", "-timings")
	if strings.Contains(out, "go command run") {
		t.Errorf("vendored: go command run:\n%s", out)
	}
	golden(t, "vendored", "openapi.json", read(t, filepath.Join(v, "docs", "openapi.json")))
	compileClient(t, filepath.Join(v, "docs", "openapi.json"))

	// With -mod=readonly the go command ignores vendor/, so unswag does
	// too, and the dependency is missing.
	t.Setenv("GOFLAGS", "-mod=readonly")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOMODCACHE", t.TempDir())
	if _, _, code := unswag(t, "gen", "-d", v, "-o", filepath.Join(v, "docs2"), "-spec-only"); code == 0 {
		t.Error("vendored: -mod=readonly still read vendor/")
	}
}

// TestGenDirs generates the API of one service in a module that holds
// several: -d names the service directory, which has the general info, and
// -dirs adds the shared handlers. Without -dirs gen warns that it found no
// operations.
func TestGenDirs(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":            "module example.com/multi\n\ngo 1.27\n",
		"cmd/svc/main.go":   "package main\n\n//\t@title\tSvc\n//\t@version\t1\n\nfunc main() {}\n",
		"cmd/other/main.go": "package main\n\n//\t@title\tOther\n//\t@version\t1\n\nfunc main() {}\n",
		"handlers/h.go":     "package handlers\n\n// H godoc\n//\n//\t@Success\t204\n//\t@Router\t/h [get]\nfunc H() {}\n",
	}
	for n, c := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, n)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := filepath.Join(dir, "cmd", "svc")
	if _, stderr, code := unswag(t, "gen", "-d", svc, "-o", filepath.Join(svc, "docs"), "-spec-only"); code != 0 || !strings.Contains(stderr, "no operations found") {
		t.Errorf("without -dirs: exit %d, stderr %q", code, stderr)
	}
	mustRun(t, "gen", "-d", svc, "-dirs", filepath.Join(dir, "handlers"), "-o", filepath.Join(svc, "docs"), "-spec-only")
	if spec := string(read(t, filepath.Join(svc, "docs", "openapi.json"))); !strings.Contains(spec, `"/h"`) || !strings.Contains(spec, `"Svc"`) {
		t.Errorf("with -dirs:\n%s", spec)
	}
	// Overlapping paths name each file once.
	if out, _, _ := unswag(t, "fmt", "-l", dir, filepath.Join(dir, "handlers")); strings.Count(out, "h.go") != 1 {
		t.Errorf("fmt -l lists h.go %d times:\n%s", strings.Count(out, "h.go"), out)
	}
}

// TestMigrateSwag rewrites swag-only spellings in a swag-formatted module,
// then compares the new spec with the one swag generated for it.
func TestMigrateSwag(t *testing.T) {
	dir := copyProject(t, "swagstyle")
	if _, _, code := unswag(t, "gen", "-d", dir, "-o", filepath.Join(dir, "docs")); code == 0 {
		t.Fatal("gen accepted swag-only spellings before migration")
	}
	plain := read(t, filepath.Join(dir, "plain.go"))
	out := mustRun(t, "migrate", "swag", "-d", dir, "-compare", filepath.Join(dir, "swagger.json"))
	if !bytes.Equal(read(t, filepath.Join(dir, "plain.go")), plain) {
		t.Error("migrate reformatted plain.go, which has nothing to rewrite")
	}
	golden(t, "swagstyle", "migrate.txt", []byte(strings.ReplaceAll(out, dir+string(filepath.Separator), "")))
	golden(t, "swagstyle", "main.go", read(t, filepath.Join(dir, "main.go")))
	mustRun(t, "gen", "-d", dir, "-o", filepath.Join(dir, "docs"), "-swagger2")
	// The Swagger 2.0 output matches swag's document operation by operation
	// and definition by definition, except where unswag reads the
	// annotations differently on purpose.
	v2 := read(t, filepath.Join(dir, "docs", "swagger.json"))
	validateSwagger2(t, v2)
	want := map[string]bool{
		// swag writes "A || B" as one requirement needing both schemes.
		"GET /either security": true,
		// swag leaves out produces without @Produce; JSON is the default.
		"GET /notes/{id} produces": true,
		// swag ignores @Body plain; migrate made it @Accept plain.
		"POST /notes/upload consumes": true,
	}
	for _, d := range swaggerDiff(t, read(t, filepath.Join(dir, "swagger.json")), v2) {
		if !want[d] {
			t.Errorf("Swagger 2.0 output differs from swag's: %s", d)
		}
		delete(want, d)
	}
	for d := range want {
		t.Errorf("expected difference from swag's document is gone: %s", d)
	}
	// Migrating again changes nothing.
	if out := mustRun(t, "migrate", "swag", "-d", dir); out != "" {
		t.Errorf("second migration printed changes:\n%s", out)
	}
}

// swaggerDiff compares two Swagger 2.0 documents by what a client
// generator reads: per operation the parameters (location, name, required,
// type, format, item type, collection format, body schema), response
// schemas, consumes, produces, security and operationId; per definition
// the property names and types. Each difference is "METHOD path field" or
// "definition name".
func swaggerDiff(t *testing.T, a, b []byte) []string {
	t.Helper()
	type schema struct {
		Ref   string `json:"$ref"`
		AllOf []struct {
			Ref string `json:"$ref"`
		} `json:"allOf"`
		Type       string             `json:"type"`
		Format     string             `json:"format"`
		Items      *schema            `json:"items"`
		Properties map[string]*schema `json:"properties"`
	}
	var label func(s *schema) string
	label = func(s *schema) string {
		switch {
		case s == nil:
			return "-"
		case s.Ref != "":
			return s.Ref
		case len(s.AllOf) == 1:
			return s.AllOf[0].Ref
		case s.Type == "array":
			return "[]" + label(s.Items)
		}
		return s.Type + "/" + s.Format
	}
	type param struct {
		In, Name, Type, Format, CollectionFormat string
		Required                                 bool
		Items                                    *schema
		Schema                                   *schema
	}
	type doc struct {
		Paths map[string]map[string]struct {
			OperationID string
			Consumes    []string
			Produces    []string
			Security    []map[string][]string
			Parameters  []param
			Responses   map[string]struct{ Schema *schema }
		}
		Definitions map[string]*schema
	}
	norm := func(raw []byte) map[string]string {
		var d doc
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for p, item := range d.Paths {
			for m, op := range item {
				k := strings.ToUpper(m) + " " + p
				var ps []string
				for _, x := range op.Parameters {
					ps = append(ps, fmt.Sprint(x.In, x.Name, x.Required, x.Type, x.Format, label(x.Items), x.CollectionFormat, label(x.Schema)))
				}
				slices.Sort(ps)
				var rs []string
				for code, r := range op.Responses {
					rs = append(rs, code+"="+label(r.Schema))
				}
				slices.Sort(rs)
				slices.Sort(op.Consumes)
				slices.Sort(op.Produces)
				out[k+" parameters"] = strings.Join(ps, "; ")
				out[k+" responses"] = strings.Join(rs, " ")
				out[k+" consumes"] = fmt.Sprint(op.Consumes)
				out[k+" produces"] = fmt.Sprint(op.Produces)
				out[k+" security"] = fmt.Sprint(op.Security)
				out[k+" operationId"] = op.OperationID
			}
		}
		for n, s := range d.Definitions {
			var ps []string
			for k, v := range s.Properties {
				ps = append(ps, k+"="+label(v))
			}
			slices.Sort(ps)
			out["definition "+n] = strings.Join(ps, " ")
		}
		return out
	}
	na, nb := norm(a), norm(b)
	var diffs []string
	for k, v := range na {
		if nb[k] != v {
			diffs = append(diffs, k)
		}
	}
	for k := range nb {
		if _, ok := na[k]; !ok {
			diffs = append(diffs, k)
		}
	}
	slices.Sort(diffs)
	return diffs
}

// TestSwagger2Unsupported asks for Swagger 2.0 output of APIs that use
// what Swagger 2.0 cannot express: a query map, an array of files and a
// cookie parameter. gen fails, names each construct by its JSON pointer,
// and writes nothing.
func TestSwagger2Unsupported(t *testing.T) {
	for project, wants := range map[string][]string{
		"jsonrules":  {"#/paths/~1/get/parameters/1/schema: an object (a map or struct) cannot be a Swagger 2.0 parameter", "/properties/many: an array of files cannot be written in Swagger 2.0"},
		"clientedge": {"#/paths/~1items~1{ids}/get/parameters/2: cookie parameters cannot be written in Swagger 2.0"},
	} {
		dir := copyProject(t, project)
		out := filepath.Join(dir, "docs")
		_, stderr, code := unswag(t, "gen", "-d", dir, "-o", out, "-spec-only", "-swagger2")
		if code != 1 {
			t.Errorf("%s: exit %d", project, code)
		}
		for _, w := range wants {
			if !strings.Contains(stderr, w) {
				t.Errorf("%s: stderr lacks %q:\n%s", project, w, stderr)
			}
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s: gen wrote output despite the error", project)
		}
	}
}

// TestClientFromSwagger2 generates a client from a Swagger 2.0 document
// and runs it against a server: allOf merged into one struct, x-nullable,
// format byte, a global parameter and response by $ref, a path-level
// parameter, csv query, header and form arrays, media types with a charset,
// a multipart file, a file response, operations named from method and path,
// and -tags keeping only the tagged operations and the schemas they use. A
// document written by swag generates a client that compiles.
func TestClientFromSwagger2(t *testing.T) {
	spec := `{"swagger": "2.0", "info": {"title": "duplicate keys keep the last", "title": "T", "version": "1"},
	  "host": "example.com", "basePath": "/v1", "schemes": ["https"],
	  "consumes": ["application/json;charset=utf-8"], "produces": ["application/json;charset=utf-8"],
	  "securityDefinitions": {"Key": {"type": "apiKey", "in": "header", "name": "X-Key"}},
	  "parameters": {"Trace": {"name": "X-Trace", "in": "header", "type": "array", "items": {"type": "string"}}},
	  "responses": {"Problem": {"description": "bad", "schema": {"$ref": "#/definitions/Problem"}},
	    "OtherResp": {"description": "only for a dropped operation", "schema": {"$ref": "#/definitions/Unused2"}}},
	  "definitions": {
	    "Problem": {"type": "object", "properties": {"msg": {"type": "string"}}},
	    "Base": {"type": "object", "required": ["id"], "properties": {"id": {"type": "integer", "format": "int64"}}},
	    "Item": {"allOf": [{"$ref": "#/definitions/Base"}, {"type": "object", "properties": {
	      "name": {"type": "string", "x-nullable": true}, "data": {"type": "string", "format": "byte"},
	      "parent": {"allOf": [{"$ref": "#/definitions/Base"}], "x-nullable": true, "description": "a nullable, described reference"}}}]},
	    "Envelope": {"type": "object", "properties": {"ok": {"type": "boolean"}, "data": {}}},
	    "Unused": {"type": "object", "properties": {"x": {"type": "string"}}},
	    "Unused2": {"type": "object", "properties": {"y": {"type": "string"}}}
	  },
	  "paths": {
	    "/items/{id}": {
	      "parameters": [{"name": "id", "in": "path", "required": true, "type": "integer", "format": "int64"}],
	      "post": {"tags": ["items"], "parameters": [
	          {"$ref": "#/parameters/Trace"},
	          {"name": "tags", "in": "query", "type": "array", "items": {"type": "string"}},
	          {"name": "item", "in": "body", "required": true, "schema": {"$ref": "#/definitions/Item"}}],
	        "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/Item"}}, "400": {"$ref": "#/responses/Problem"},
	          "default": {"description": "any other error", "schema": {"$ref": "#/definitions/Problem"}}}}},
	    "x-vendor": {"ignored": true},
	    "/download": {"get": {"tags": ["files"], "responses": {"200": {"description": "a file; no produces", "schema": {"type": "file"}}}}},
	    "/envelope": {"get": {"tags": ["items"], "produces": ["*/*"], "responses": {"200": {"description": "swag's Response{data=Item}",
	      "schema": {"allOf": [{"$ref": "#/definitions/Envelope"}, {"type": "object", "properties": {"data": {"$ref": "#/definitions/Item"}}}]}}}}},
	    "/login": {"post": {"tags": ["items"], "consumes": ["application/x-www-form-urlencoded; charset=utf-8"],
	      "parameters": [{"name": "user", "in": "formData", "type": "string", "required": true}],
	      "responses": {"204": {"description": "a 204 never has a body, whatever its schema says", "schema": {"type": "string"}}}}},
	    "/upload": {"post": {"tags": ["files"], "consumes": ["multipart/form-data"], "produces": ["application/octet-stream"],
	      "parameters": [{"name": "file", "in": "formData", "type": "file", "required": true},
	        {"name": "ids", "in": "formData", "type": "array", "items": {"type": "string"}},
	        {"name": "more", "in": "formData", "type": "array", "items": {"type": "file"}, "collectionFormat": "csv"}],
	      "responses": {"200": {"description": "the file back", "schema": {"type": "file"}}}}},
	    "/other": {"get": {"tags": ["other"], "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/Unused"}}, "404": {"$ref": "#/responses/OtherResp"}}}}
	  }}`
	dir := t.TempDir()
	files := map[string]string{
		"swagger.json": spec,
		"go.mod":       "module example.com/sw2\n\ngo 1.27\n",
		"run_test.go": `package sw2

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"example.com/sw2/c"
)

func TestRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/items/7":
			if r.Header.Get("Content-Type") != "application/json;charset=utf-8" || r.Header.Get("X-Trace") != "a,b" || r.URL.RawQuery != "tags=x%2Cy" {
				t.Errorf("request: %q %q %q", r.Header.Get("Content-Type"), r.Header.Get("X-Trace"), r.URL.RawQuery)
			}
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.Header().Set("Content-Type", "application/json;charset=utf-8")
			if in["id"] == json.Number("8") || in["id"] == float64(8) {
				w.WriteHeader(500)
				w.Write([]byte(` + "`" + `{"msg":"default"}` + "`" + `))
				return
			}
			if in["name"] == nil {
				w.WriteHeader(400)
				w.Write([]byte(` + "`" + `{"msg":"no name"}` + "`" + `))
				return
			}
			json.NewEncoder(w).Encode(in)
		case "/v1/upload":
			f, _, err := r.FormFile("file")
			if err != nil || r.FormValue("ids") != "x,y" || len(r.MultipartForm.File["more"]) != 2 {
				t.Errorf("upload: %v, ids %q, %d more files", err, r.FormValue("ids"), len(r.MultipartForm.File["more"]))
				return
			}
			b, _ := io.ReadAll(f)
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(b)
		case "/v1/download":
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Errorf("download Accept: %q", r.Header.Get("Accept"))
			}
			w.Write([]byte("PDF bytes"))
		case "/v1/envelope":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(` + "`" + `{"ok":true,"data":{"id":3}}` + "`" + `))
		case "/v1/login":
			if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded; charset=utf-8" || r.FormValue("user") != "u" {
				t.Errorf("login: %q %q", r.Header.Get("Content-Type"), r.FormValue("user"))
			}
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	cl := c.New(srv.URL + "/v1")
	item, err := cl.PostItemsID(t.Context(), c.PostItemsIDParams{ID: 7, XTrace: []string{"a", "b"}, Tags: []string{"x", "y"},
		Body: c.Item{ID: 7, Name: c.Ptr("n"), Data: []byte("hi")}})
	if err != nil || item.ID != 7 || *item.Name != "n" || string(item.Data) != "hi" {
		t.Errorf("item: %+v, %v", item, err)
	}
	_, err = cl.PostItemsID(t.Context(), c.PostItemsIDParams{ID: 7, XTrace: []string{"a", "b"}, Tags: []string{"x", "y"}, Body: c.Item{ID: 7}})
	var apiErr *c.APIError
	if !errors.As(err, &apiErr) || *apiErr.Decoded.(*c.Problem).Msg != "no name" {
		t.Errorf("400: %v", err)
	}
	// default is an error beside a success: the method returns the item.
	_, err = cl.PostItemsID(t.Context(), c.PostItemsIDParams{ID: 7, XTrace: []string{"a", "b"}, Tags: []string{"x", "y"}, Body: c.Item{ID: 8, Name: c.Ptr("n")}})
	if !errors.As(err, &apiErr) || *apiErr.Decoded.(*c.Problem).Msg != "default" {
		t.Errorf("default: %v", err)
	}
	var _ *c.Base = c.Item{}.Parent // a nullable, described reference is a pointer
	b, err := cl.PostUpload(t.Context(), c.PostUploadParams{Body: c.PostUploadBody{File: []byte("data"), IDs: []string{"x", "y"}, More: [][]byte{[]byte("1"), []byte("2")}}})
	if err != nil || string(b) != "data" {
		t.Errorf("upload: %q, %v", b, err)
	}
	if d, err := cl.GetDownload(t.Context(), c.GetDownloadParams{}); err != nil || string(d) != "PDF bytes" {
		t.Errorf("download: %q, %v", d, err)
	}
	if e, err := cl.GetEnvelope(t.Context(), c.GetEnvelopeParams{}); err != nil || !*e.Ok || e.Data.ID != 3 {
		t.Errorf("envelope: %+v, %v", e, err)
	}
	if err := cl.PostLogin(t.Context(), c.PostLoginParams{Body: c.PostLoginBody{User: "u"}}); err != nil {
		t.Errorf("login: %v", err)
	}
}
`,
	}
	for n, content := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustRun(t, "client", "-spec", filepath.Join(dir, "swagger.json"), "-o", filepath.Join(dir, "c"), "-tags", "items,files")
	models := string(read(t, filepath.Join(dir, "c", "models.go")))
	if strings.Contains(models, "Unused") || strings.Contains(string(read(t, filepath.Join(dir, "c", "operations.go"))), "GetOther") {
		// Unused2 is reachable only through a global response of the
		// dropped operation.
		t.Error("-tags kept an untagged operation or its schema")
	}
	goTest(t, dir, "./...")

	// A document swag wrote: definitions, body parameters named json, no
	// operationIds.
	compileClient(t, filepath.Join(projects, "swagstyle", "swagger.json"))

	// What has no OpenAPI 3.1 equivalent is an error with its pointer in
	// the Swagger 2.0 document.
	for name, c := range map[string]struct{ doc, want string }{
		"collection format": {`{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": {"/x": {"get": {"parameters": [
		    {"name": "q", "in": "query", "type": "array", "items": {"type": "string"}, "collectionFormat": "ssv"}], "responses": {"200": {"description": "ok"}}}}}}`,
			`#/paths/~1x/get/parameters/0/collectionFormat: collectionFormat ssv is not supported`},
		"paths of the wrong type": {`{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": []}`,
			`#/paths: must be an object`},
		"two body parameters": {`{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": {"/x": {"post": {"parameters": [
		    {"name": "a", "in": "body", "schema": {"type": "string"}}, {"name": "b", "in": "body", "schema": {"type": "string"}}],
		    "responses": {"204": {"description": "ok"}}}}}}`,
			`#/paths/~1x/post/parameters/1: an operation can have only one body parameter`},
		"missing definition": {`{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": {"/x": {"get": {"responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/Nope"}}}}}}}`,
			`#/paths/~1x/get/responses/200/schema/$ref: no definition "#/definitions/Nope"`},
		"allOf cycle": {`{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": {}, "definitions": {
		    "A": {"allOf": [{"$ref": "#/definitions/B"}, {"properties": {"a": {"type": "string"}}}]},
		    "B": {"allOf": [{"$ref": "#/definitions/A"}, {"properties": {"b": {"type": "string"}}}]}}}`,
			`allOf members refer back to`},
		"trace": {`{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": {"/x": {"trace": {"responses": {"200": {"description": "ok"}}}}}}`,
			`#/paths/~1x/trace: Swagger 2.0 has no trace operations`},
		"mistyped field": {`{"openapi": "3.1.0", "info": {"title": "T", "version": "1"}, "paths": {"/x": {"get": {"operationId": "X",
		    "parameters": [{"name": "q", "in": "query", "required": "true", "schema": {"type": "string"}}], "responses": {"204": {"description": "ok"}}}}}}`,
			`#/paths/~1x/get/parameters/0/required: want a boolean, got a string`},
	} {
		p := filepath.Join(t.TempDir(), "swagger.json")
		if err := os.WriteFile(p, []byte(c.doc), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, stderr, code := unswag(t, "client", "-spec", p, "-o", filepath.Join(t.TempDir(), "c")); code != 1 || !strings.Contains(stderr, c.want) {
			t.Errorf("%s: exit %d, stderr %q", name, code, stderr)
		}
	}
	// A name from the document that carries a terminal escape sequence is
	// shown escaped.
	esc := filepath.Join(t.TempDir(), "openapi.json")
	if err := os.WriteFile(esc, []byte(`{"openapi": "3.1.0", "info": {"title": "T", "version": "1"}, "paths": {}, "components": {"schemas": {
	    "A": {"type": "object", "properties": {"\u001b[2J\"": {"type": "string"}}}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := unswag(t, "client", "-spec", esc, "-o", filepath.Join(t.TempDir(), "c")); code != 1 || strings.ContainsRune(stderr, 0x1b) || !strings.Contains(stderr, `\x1b[2J`) {
		t.Errorf("escape sequence: exit %d, stderr %q", code, stderr)
	}
	// A validation error in the converted document names the file
	// -openapi-out writes, which the pointer refers to.
	bad := filepath.Join(t.TempDir(), "swagger.json")
	if err := os.WriteFile(bad, []byte(`{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": {"/x": {"get": {"parameters": [
	    {"name": "q", "in": "query", "type": "array", "items": {"type": "array", "items": {"type": "string"}}}], "responses": {"200": {"description": "ok"}}}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	conv := filepath.Join(t.TempDir(), "openapi.json")
	if _, stderr, code := unswag(t, "client", "-spec", bad, "-o", filepath.Join(t.TempDir(), "c"), "-openapi-out", conv); code != 1 || !strings.Contains(stderr, conv) {
		t.Errorf("-openapi-out: exit %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(conv); err != nil {
		t.Error(err)
	}
}

// TestClientGoSwaggerCompat generates a -goswagger-compat client from the
// go-swagger parity corpus and checks, against a server, the bytes a
// go-swagger v0.33.1 client sends and how it reads responses (the parity
// test in internal/goswaggerparity checks these against go-swagger itself):
// a required field left unset is null, an optional one is left out, an
// unset array is null, keys are sorted, <, > and & are not escaped, the
// body ends with a newline, Accept is the produces list on every
// operation, an empty 2xx body is the zero value, an error body that does
// not decode is a decoding error and one with trailing bytes is decoded.
// An OpenAPI 3.1 document is refused.
func TestClientGoSwaggerCompat(t *testing.T) {
	dir := t.TempDir()
	spec := filepath.Join("..", "goswaggerparity", "testdata", "compat.json")
	run := `package gsc

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/gsc/c"
)

func TestRun(t *testing.T) {
	var got string
	status, body := 200, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.RequestURI() + " Accept=" + strings.Join(r.Header.Values("Accept"), "|") + " " + string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	defer srv.Close()
	cl := c.New(srv.URL + "/v1")
	ctx := t.Context()
	expect := func(want string) {
		t.Helper()
		if got != want {
			t.Errorf("request\n got: %q\nwant: %q", got, want)
		}
	}

	// The card of a payment by token: only its type is known.
	if _, err := cl.PatchThing(ctx, c.PatchThingParams{ID: 1, Body: c.PatchThingBody{Card: &c.PatchThingBodyCard{Type: "visa"}, ReturnURL: "https://x/?a=1&b=<2>"}}); err != nil {
		t.Errorf("patch: %v", err)
	}
	expect("PATCH /v1/things/1 Accept=application/json " + ` + "`" + `{"card":{"expirationMonth":null,"number":null,"type":"visa"},"lineItems":null,"returnUrl":"https://x/?a=1&b=<2>"}` + "`" + ` + "\n")

	// Everything unset: required fields null, optional ones out, x-order first.
	status = 201
	if _, err := cl.CreateThing(ctx, c.CreateThingParams{Body: c.Thing{}}); err != nil {
		t.Errorf("create: %v", err)
	}
	expect("POST /v1/things Accept=application/json " + ` + "`" + `{"child":null,"children":null,"flag":null,"id":null,"kind":null,"list":null,"loud":"","matrix":null,"meta":null,"name":null,"names":null,"ratio":null,"ro":"","tags":null}` + "`" + ` + "\n")

	// Accept is the produces list, one value each, even with no response body.
	status, body = 200, "{\"id\":3}"
	if th, err := cl.GetThing(ctx, c.GetThingParams{ID: 3}); err != nil || *th.ID != 3 {
		t.Errorf("get: %+v, %v", th, err)
	}
	expect("GET /v1/things/3 Accept=application/json|application/hal+json ")
	status, body = 204, ""
	if err := cl.DeleteThing(ctx, c.DeleteThingParams{ID: 3}); err != nil {
		t.Errorf("delete: %v", err)
	}
	expect("DELETE /v1/things/3 Accept=application/json;charset=utf-8 ")

	// An empty 2xx body is the zero value.
	status, body = 200, ""
	if ch, err := cl.PatchThing(ctx, c.PatchThingParams{ID: 1, Body: c.PatchThingBody{Card: &c.PatchThingBodyCard{}}}); err != nil || ch == nil || ch.X != nil {
		t.Errorf("empty 200: %+v, %v", ch, err)
	}
	// An error body with bytes after its value is decoded; one that is
	// not JSON is a decoding error, not an *APIError.
	var apiErr *c.APIError
	status, body = 400, ` + "`" + `{"message":"m"}xyz` + "`" + `
	_, err := cl.PatchThing(ctx, c.PatchThingParams{ID: 1, Body: c.PatchThingBody{Card: &c.PatchThingBodyCard{}}})
	if !errors.As(err, &apiErr) || apiErr.Decoded.(*c.Problem).Message != "m" {
		t.Errorf("400 with trailing bytes: %v", err)
	}
	status, body = 400, "<html>bad gateway</html>"
	_, err = cl.PatchThing(ctx, c.PatchThingParams{ID: 1, Body: c.PatchThingBody{Card: &c.PatchThingBodyCard{}}})
	if err == nil || errors.As(err, &apiErr) || !strings.Contains(err.Error(), "decoding the 400 response") {
		t.Errorf("400 that is not JSON: %v", err)
	}
}
`
	for n, content := range map[string]string{"go.mod": "module example.com/gsc\n\ngo 1.27\n", "run_test.go": run} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustRun(t, "client", "-goswagger-compat", "-spec", spec, "-o", filepath.Join(dir, "c"))
	goTest(t, dir, "./...")

	_, stderr, code := unswag(t, "client", "-goswagger-compat", "-spec", filepath.Join(projects, "petstore", "want", "docs", "openapi.json"), "-o", filepath.Join(dir, "never"))
	if code == 0 || !strings.Contains(stderr, "-goswagger-compat needs a Swagger 2.0 document") {
		t.Errorf("OpenAPI 3.1 input: exit %d, %s", code, stderr)
	}
}

// TestClientFromSwagger2Edges runs a client generated with -tags from a
// Swagger 2.0 document whose names, media types and statuses need care:
// escaped definition names, a binary definition by reference, a JSON
// error from a PDF endpoint, a declared Accept header, text, a default
// success answered with 204, a ".." path parameter, and reference cycles. Constraints survive
// in the -openapi-out document.
func TestClientFromSwagger2Edges(t *testing.T) {
	spec := `{"swagger": "2.0", "info": {"title": "T & <b>", "version": "1"}, "host": "api.example.com", "basePath": "/v1",
	  "parameters": {"Unused": {"name": "u", "in": "query", "type": "string"}},
	  "definitions": {
	    "A/B": {"type": "object", "properties": {"x": {"type": "integer"}, "kind": {"$ref": "#/definitions/Kind"}}},
	    "Kind": {"type": "string", "enum": ["a", "b"], "x-enum-varnames": ["Alpha", "Beta"]},
	    "File": {"type": "string", "format": "binary"},
	    "Problem": {"type": "object", "properties": {"msg": {"type": "string"}}},
	    "Loop1": {"$ref": "#/definitions/Loop2"}, "Loop2": {"$ref": "#/definitions/Loop1"},
	    "Num": {"type": "number", "exclusiveMinimum": true, "multipleOf": 2, "discriminator": "ignored"}
	  },
	  "paths": {
	    "/ab": {"get": {"tags": ["e"], "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/A~1B"}},
	      "304": {"description": "not modified", "schema": {"$ref": "#/definitions/A~1B"}}}}},
	    "/file": {"get": {"tags": ["e"], "produces": ["application/json", "application/octet-stream"],
	      "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/File"}}}}},
	    "/pdf": {"get": {"tags": ["e"], "produces": ["application/pdf"], "responses": {"200": {"description": "ok", "schema": {"type": "file"}},
	      "400": {"description": "bad", "schema": {"$ref": "#/definitions/Problem"}}}}},
	    "/multi": {"post": {"tags": ["e"], "consumes": ["Multipart/Form-Data"], "parameters": [{"name": "a", "in": "formData", "type": "string"}],
	      "responses": {"204": {"description": "ok"}}}},
	    "/def": {"get": {"tags": ["e"], "responses": {"default": {"description": "any", "schema": {"$ref": "#/definitions/A~1B"}}}}},
	    "/accept": {"get": {"tags": ["e"], "produces": ["application/vnd.v2+json"], "parameters": [{"name": "Accept", "in": "header", "type": "string"}],
	      "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/A~1B"}}}}},
	    "/text": {"get": {"tags": ["e"], "produces": ["text/plain"], "responses": {"200": {"description": "ok", "schema": {"type": "string"}}}}},
	    "/loop": {"get": {"tags": ["e"], "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/Loop1"}}}}},
	    "/num": {"get": {"tags": ["e"], "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/Num"}}}}},
	    "/other": {"get": {"tags": ["other"], "parameters": [{"$ref": "#/parameters/Unused"}], "responses": {"204": {"description": "ok"}}}},
	    "/items/{id}": {"get": {"tags": ["e"], "parameters": [{"name": "id", "in": "path", "required": true, "type": "string"}], "responses": {"204": {"description": "ok"}}}}
	  }}`
	dir := t.TempDir()
	files := map[string]string{
		"swagger.json": spec,
		"go.mod":       "module example.com/sw2e\n\ngo 1.27\n",
		"run_test.go": `package sw2e

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/sw2e/c"
)

func TestRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/ab", "/v1/accept":
			if want := map[string]string{"/v1/ab": "application/json", "/v1/accept": "application/vnd.v3+json"}[r.URL.Path]; r.Header.Get("Accept") != want {
				t.Errorf("%s Accept: %q", r.URL.Path, r.Header.Get("Accept"))
			}
			w.Write([]byte(` + "`" + `{"x": 9007199254740993, "kind": "b"}` + "`" + `))
		case "/v1/file":
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Errorf("file Accept: %q", r.Header.Get("Accept"))
			}
			w.Write([]byte("raw"))
		case "/v1/pdf":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			w.Write([]byte(` + "`" + `{"msg": "no pdf"}` + "`" + `))
		case "/v1/multi":
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data; boundary=") || r.FormValue("a") != "v" {
				t.Errorf("multi: %q %q", r.Header.Get("Content-Type"), r.FormValue("a"))
			}
			w.WriteHeader(204)
		case "/v1/def":
			w.WriteHeader(204)
		case "/v1/text":
			w.Write([]byte("hello"))
		case "/v1/items/..":
			// A dot segment stays a value, not a move up the path.
			if r.URL.EscapedPath() != "/v1/items/%2E%2E" {
				t.Errorf("items path: %q", r.URL.EscapedPath())
			}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected path %q", r.URL.EscapedPath())
		}
	}))
	defer srv.Close()
	cl := c.New(srv.URL + "/v1")
	if c.DefaultBaseURL != "https://api.example.com/v1" {
		t.Errorf("DefaultBaseURL %q", c.DefaultBaseURL)
	}
	// An integer without a format is int64; x-enum-varnames are the constants.
	ab, err := cl.GetAb(t.Context(), c.GetAbParams{})
	if err != nil || *ab.X != 9007199254740993 || *ab.Kind != c.Beta {
		t.Errorf("ab: %+v, %v", ab, err)
	}
	if ab, err := cl.GetAccept(t.Context(), c.GetAcceptParams{Accept: c.Ptr("application/vnd.v3+json")}); err != nil || *ab.X != 9007199254740993 {
		t.Errorf("accept: %+v, %v", ab, err)
	}
	if b, err := cl.GetFile(t.Context(), c.GetFileParams{}); err != nil || string(b) != "raw" {
		t.Errorf("file: %q, %v", b, err)
	}
	_, err = cl.GetPdf(t.Context(), c.GetPdfParams{})
	var apiErr *c.APIError
	if !errors.As(err, &apiErr) || apiErr.Operation != "GetPdf" || *apiErr.Decoded.(*c.Problem).Msg != "no pdf" {
		t.Errorf("pdf: %v", err)
	}
	if err := cl.PostMulti(t.Context(), c.PostMultiParams{Body: &c.PostMultiBody{A: c.Ptr("v")}}); err != nil {
		t.Errorf("multi: %v", err)
	}
	if d, err := cl.GetDef(t.Context(), c.GetDefParams{}); err != nil || d != nil {
		t.Errorf("default answered with 204: %v, %v", d, err)
	}
	if s, err := cl.GetText(t.Context(), c.GetTextParams{}); err != nil || *s != "hello" {
		t.Errorf("text: %v, %v", s, err)
	}
	if err := cl.GetItemsID(t.Context(), c.GetItemsIDParams{ID: ".."}); err != nil {
		t.Errorf("items: %v", err)
	}
	var _ c.Loop1 // a reference cycle compiles
}
`,
	}
	for n, content := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	conv := filepath.Join(dir, "openapi.json")
	mustRun(t, "client", "-spec", filepath.Join(dir, "swagger.json"), "-o", filepath.Join(dir, "c"), "-tags", "e", "-openapi-out", conv)
	if ops := string(read(t, filepath.Join(dir, "c", "operations.go"))); strings.Contains(ops, "case 304") || strings.Contains(ops, "GetOther") {
		t.Error("a 304 decodes a body, or -tags kept an untagged operation")
	}
	out := string(read(t, conv))
	for _, want := range []string{`"$ref": "#/components/schemas/A~1B"`, `"title": "T & <b>"`, `"multipleOf": 2`, `"format": "int64"`} {
		if !strings.Contains(out, want) {
			t.Errorf("-openapi-out lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "exclusiveMinimum") || strings.Contains(out, `"parameters": {`) {
		t.Errorf("-openapi-out keeps exclusiveMinimum without a minimum, or the unused global parameter:\n%s", out)
	}
	goTest(t, dir, "./...")

	// A misspelt tag and a malformed required list are errors, not an
	// empty client and a panic.
	if _, stderr, code := unswag(t, "client", "-spec", filepath.Join(dir, "swagger.json"), "-o", filepath.Join(t.TempDir(), "c"), "-tags", "E"); code != 1 || !strings.Contains(stderr, "no operation has any of the tags E") {
		t.Errorf("misspelt tag: exit %d, stderr %q", code, stderr)
	}
	bad := filepath.Join(t.TempDir(), "swagger.json")
	if err := os.WriteFile(bad, []byte(`{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": {}, "definitions": {
	    "A": {"allOf": [{"type": "object", "required": [{}], "properties": {"a": {"type": "string"}}}]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := unswag(t, "client", "-spec", bad, "-o", filepath.Join(t.TempDir(), "c")); code != 1 || !strings.Contains(stderr, "#/definitions/A/allOf: a required entry must be a string") {
		t.Errorf("required entry: exit %d, stderr %q", code, stderr)
	}
}

// TestJSONRules generates schemas for types that exercise encoding/json's
// field rules, then validates the JSON that encoding/json actually produces
// for those types against the generated schemas.
func TestJSONRules(t *testing.T) {
	dir := copyProject(t, "jsonrules")
	mustRun(t, "gen", "-d", dir, "-o", filepath.Join(dir, "docs"), "-spec-only")
	spec := read(t, filepath.Join(dir, "docs", "openapi.json"))
	validateOAS(t, spec)
	golden(t, "jsonrules", "openapi.json", spec)
	compileClient(t, filepath.Join(dir, "docs", "openapi.json"))
	if testing.Short() {
		return
	}
	cmd := exec.Command("go", "run", "./cmd/sample")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go run ./cmd/sample: %v", err)
	}
	// jsonschema.UnmarshalJSON keeps numbers exact (1<<63 is in an enum).
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec))
	if err != nil {
		t.Fatal(err)
	}
	// Objects are closed, so a property encoding/json writes under a name
	// the schema lacks fails validation.
	closeObjects(doc)
	c := jsonschema.NewCompiler()
	if err := c.AddResource("file:///openapi.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("file:///openapi.json#/components/schemas/api.All")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(line))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err != nil {
			t.Errorf("encoding/json output does not match the schema:\n%s\n%v", line, err)
		}
	}
}

func closeObjects(v any) {
	switch v := v.(type) {
	case map[string]any:
		if _, ok := v["properties"]; ok {
			if _, ok := v["additionalProperties"]; !ok {
				v["additionalProperties"] = false
			}
		}
		for _, x := range v {
			closeObjects(x)
		}
	case []any:
		for _, x := range v {
			closeObjects(x)
		}
	}
}

// TestClientEdges generates a client for the clientedge module and runs its
// test, which calls each edge case against the real handlers.
func TestClientEdges(t *testing.T) {
	dir := copyProject(t, "clientedge")
	mustRun(t, "gen", "-d", dir, "-o", filepath.Join(dir, "docs"), "-spec-only")
	spec := read(t, filepath.Join(dir, "docs", "openapi.json"))
	validateOAS(t, spec)
	golden(t, "clientedge", "openapi.json", spec)
	mustRun(t, "client", "-spec", filepath.Join(dir, "docs", "openapi.json"), "-o", filepath.Join(dir, "client", "edgeclient"))
	for _, f := range []string{"models.go", "operations.go"} {
		b := read(t, filepath.Join(dir, "client", "edgeclient", f))
		golden(t, "clientedge", "client/"+f, b)
		gofmtClean(t, f, b)
	}
	goTest(t, dir, "./...")
}

// TestClientRejectsUnsupported feeds the client generator OpenAPI documents
// with constructs outside the subset unswag writes. Each must fail with the
// construct's JSON pointer instead of generating code that is wrong at run
// time.
func TestClientRejectsUnsupported(t *testing.T) {
	base := read(t, filepath.Join(projects, "petstore", "want", "docs", "openapi.json"))
	cases := map[string]struct {
		edit func(doc map[string]any)
		want string
	}{
		"oneOf": {func(d map[string]any) {
			schemas(d)["Shape"] = map[string]any{"oneOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "integer"}}}
		}, `#/components/schemas/Shape/oneOf: keyword "oneOf" is not supported`},
		"allOf": {func(d map[string]any) {
			schemas(d)["models.Owner"].(map[string]any)["allOf"] = []any{}
		}, `#/components/schemas/models.Owner/allOf: keyword "allOf" is not supported`},
		"external ref": {func(d map[string]any) {
			schemas(d)["Ext"] = map[string]any{"$ref": "other.json#/Thing"}
		}, `#/components/schemas/Ext/$ref: only local #/components/schemas/ references are supported`},
		"empty content": {func(d map[string]any) {
			op(d, "/pets", "post")["requestBody"].(map[string]any)["content"] = map[string]any{}
		}, `#/paths/~1pets/post/requestBody/content: content has no media types`},
		"status pattern": {func(d map[string]any) {
			op(d, "/pets", "get")["responses"].(map[string]any)["2XX"] = map[string]any{"description": "ok"}
		}, `#/paths/~1pets/get/responses/2XX: status "2XX"`},
		"null path item": {func(d map[string]any) {
			d["paths"].(map[string]any)["/x"] = nil
		}, `#/paths/~1x: must be an object`},
		"null response": {func(d map[string]any) {
			op(d, "/pets", "get")["responses"].(map[string]any)["200"] = nil
		}, `#/paths/~1pets/get/responses/200: must be an object`},
		"response ref": {func(d map[string]any) {
			op(d, "/pets", "get")["responses"].(map[string]any)["200"] = map[string]any{"$ref": "#/components/responses/R"}
		}, `#/paths/~1pets/get/responses/200/$ref: references outside schemas are not supported`},
		"null schema": {func(d map[string]any) {
			schemas(d)["N"] = nil
		}, `#/components/schemas/N: a schema must be an object`},
		"parameter style": {func(d map[string]any) {
			op(d, "/pets", "get")["parameters"].([]any)[1].(map[string]any)["style"] = "spaceDelimited"
		}, `#/paths/~1pets/get/parameters/1/style: parameter field "style" is not supported`},
		"nested array parameter": {func(d map[string]any) {
			op(d, "/pets", "get")["parameters"].([]any)[1].(map[string]any)["schema"] = map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}
		}, `a parameter must be a scalar, an array of scalars`},
		"xml object body": {func(d map[string]any) {
			rb := op(d, "/pets", "post")["requestBody"].(map[string]any)
			rb["content"] = map[string]any{"application/xml": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/models.NewPet"}}}
		}, `a application/xml body must be a string or binary schema`},
		"route without slash": {func(d map[string]any) {
			d["paths"].(map[string]any)["pets"] = map[string]any{}
		}, `#/paths/pets: a path must start with /`},
		"comma in a property name": {func(d map[string]any) {
			schemas(d)["P"] = map[string]any{"type": "object", "properties": map[string]any{"sort,asc": map[string]any{"type": "string"}}}
		}, `#/components/schemas/P/properties/sort,asc: property name "sort,asc" cannot be a Go struct tag name`},
		"backtick in a property name": {func(d map[string]any) {
			schemas(d)["P"] = map[string]any{"type": "object", "properties": map[string]any{"a`b": map[string]any{"type": "string"}}}
		}, "cannot be a Go struct tag name"},
		"enum value of another type": {func(d map[string]any) {
			schemas(d)["E"] = map[string]any{"type": "integer", "enum": []any{1, 1.5}}
		}, `#/components/schemas/E/enum/1: enum value 1.5 does not fit type integer`},
		"properties and additionalProperties": {func(d map[string]any) {
			schemas(d)["B"] = map[string]any{"type": "object", "properties": map[string]any{"k": map[string]any{"type": "string"}}, "additionalProperties": map[string]any{"type": "integer"}}
		}, `#/components/schemas/B: properties together with additionalProperties is not supported`},
		"operation servers": {func(d map[string]any) {
			op(d, "/pets", "get")["servers"] = []any{map[string]any{"url": "https://other.example"}}
		}, `#/paths/~1pets/get/servers: operation-level "servers" is not supported`},
		"paths array": {func(d map[string]any) {
			d["paths"] = []any{}
		}, `#/paths: must be an object`},
		"null type": {func(d map[string]any) {
			schemas(d)["N"] = map[string]any{"type": nil}
		}, `#/components/schemas/N/type: type must be a string or an array of strings`},
		"apostrophe in a property name": {func(d map[string]any) {
			schemas(d)["P"] = map[string]any{"type": "object", "properties": map[string]any{"a'b": map[string]any{"type": "string"}}}
		}, "cannot be a Go struct tag name"},
		"explode on a scalar": {func(d map[string]any) {
			op(d, "/pets", "get")["parameters"].([]any)[2].(map[string]any)["explode"] = false
		}, `#/paths/~1pets/get/parameters/2/explode: only explode: false on a query array is supported`},
		"int32 enum out of range": {func(d map[string]any) {
			schemas(d)["E"] = map[string]any{"type": "integer", "format": "int32", "enum": []any{3000000000}}
		}, `#/components/schemas/E/enum/0: enum value 3000000000 does not fit type integer`},
		"float enum out of range": {func(d map[string]any) {
			schemas(d)["F"] = map[string]any{"type": "number", "format": "float", "enum": []any{1e100}}
		}, `#/components/schemas/F/enum/0: enum value`},
		"version": {func(d map[string]any) {
			d["openapi"] = "3.1foo"
		}, `#/openapi: want 3.1.x`},
		"cyclic array parameter": {func(d map[string]any) {
			schemas(d)["Tree"] = map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Tree"}}
			op(d, "/pets", "get")["parameters"].([]any)[2].(map[string]any)["schema"] = map[string]any{"$ref": "#/components/schemas/Tree"}
		}, `#/paths/~1pets/get/parameters/2/schema: a parameter must be a scalar`},
		"cyclic anyOf parameter": {func(d map[string]any) {
			schemas(d)["A"] = map[string]any{"anyOf": []any{map[string]any{"$ref": "#/components/schemas/B"}, map[string]any{"type": "null"}}}
			schemas(d)["B"] = map[string]any{"anyOf": []any{map[string]any{"$ref": "#/components/schemas/A"}, map[string]any{"type": "null"}}}
			op(d, "/pets", "get")["parameters"].([]any)[2].(map[string]any)["schema"] = map[string]any{"$ref": "#/components/schemas/A"}
		}, `#/paths/~1pets/get/parameters/2/schema: a parameter must be a scalar`},
		"enum on a date-time": {func(d map[string]any) {
			schemas(d)["W"] = map[string]any{"type": "string", "format": "date-time", "enum": []any{"2026-01-01T00:00:00Z"}}
		}, `#/components/schemas/W/enum: enum is supported on plain strings, numbers and booleans only`},
		"form encoding on a scalar": {func(d map[string]any) {
			rb := op(d, "/pets/{id}/photo", "put")["requestBody"].(map[string]any)
			mt := rb["content"].(map[string]any)["multipart/form-data"].(map[string]any)
			mt["encoding"] = map[string]any{"photo": map[string]any{"style": "form", "explode": false}}
		}, `/encoding/photo: only {style: form, explode: false} on an array field is supported`},
		"union": {func(d map[string]any) {
			schemas(d)["U"] = map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "integer"}}}
		}, `#/components/schemas/U/anyOf: only anyOf [X, {type: null}]`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal(base, &doc); err != nil {
				t.Fatal(err)
			}
			c.edit(doc)
			b, _ := json.Marshal(doc)
			dir := t.TempDir()
			spec := filepath.Join(dir, "openapi.json")
			if err := os.WriteFile(spec, b, 0o644); err != nil {
				t.Fatal(err)
			}
			_, stderr, code := unswag(t, "client", "-spec", spec, "-o", filepath.Join(dir, "c"))
			if code != 1 || !strings.Contains(stderr, c.want) {
				t.Errorf("exit %d, stderr:\n%s\nwant it to contain %q", code, stderr, c.want)
			}
		})
	}
	// A stray ] after the document is data after it, not the end.
	trailing := filepath.Join(t.TempDir(), "openapi.json")
	if err := os.WriteFile(trailing, append(slices.Clone(base), ']'), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := unswag(t, "client", "-spec", trailing, "-o", filepath.Join(t.TempDir(), "c")); code != 1 || !strings.Contains(stderr, "data after the JSON document") {
		t.Errorf("trailing ]: exit %d, %s", code, stderr)
	}
	// A package name that is not an identifier gets a hint, not a syntax error.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "openapi.json"), base, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, _ := unswag(t, "client", "-spec", filepath.Join(dir, "openapi.json"), "-o", filepath.Join(dir, "out-dir")); !strings.Contains(stderr, "pass -package") {
		t.Errorf("bad package name: %s", stderr)
	}
}

func schemas(d map[string]any) map[string]any {
	return d["components"].(map[string]any)["schemas"].(map[string]any)
}

func op(d map[string]any, path, method string) map[string]any {
	return d["paths"].(map[string]any)[path].(map[string]any)[method].(map[string]any)
}

// TestMigrateSwagEndOfFile removes a redundant @Body that is the last line
// of a file without a trailing newline.
func TestMigrateSwagEndOfFile(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":  "module example.com/eof\n\ngo 1.27\n",
		"main.go": "package main\n\n//\t@title\tEOF\n//\t@version\t1\n\nfunc main() {}\n",
		"op.go":   "package main\n\n// Op godoc\n//\n//\t@Accept\tjson\n//\t@Success\t204\n//\t@Router\t/op [post]\nfunc Op() {}\n\n//\t@Router\t/x [get]\n//\t@Accept\tjson\n//\t@Body\tjson",
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stdout, stderr, code := unswag(t, "migrate", "swag", "-n", "-d", dir)
	if code != 0 || !strings.Contains(stdout, "op.go:12: removed @Body") {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
}

// TestMigrateSwagRewrites migrates swag spellings that need care: //@Key
// without a space, attribute names inside descriptions and examples, a query
// array without collectionFormat, @Body under a MIME alias, and a redundant
// @Body first in a CRLF comment group. The result generates, and a
// second migration changes nothing.
func TestMigrateSwagRewrites(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":  "module example.com/rewrites\n\ngo 1.27\n",
		"main.go": "package main\n\n//\t@title\tRewrites\n//\t@version\t1\n\nfunc main() {}\n",
		"op.go": "package main\n\n// List godoc\n//\n//@Summary\tList\n" +
			"//\t@Param\tq\tquery\tstring\ttrue\t\"one of Enums(a) maybe\"\tEnums(A,B)\n" +
			"//\t@Param\tx\tquery\tstring\tfalse\t\"d\"\texample(Enums(a))\tEnums(a,b)\n" +
			"//\t@Param\tids\tquery\t[]string\tfalse\t\"IDs\"\n" +
			"//\t@Param\tmany\tquery\t[]string\tfalse\t\"Many\"\tcollectionFormat(multi)\n" +
			"//\t@Param\ttags\tformData\t[]string\tfalse\t\"Tags\"\n" +
			"//\t@Accept\tjson\n//\t@Body\tapplication/json\n//\t@Success\t204\t{string}\tstring\t\"done\"\n//@Router\t/list [post]\nfunc List() {}\n" +
			"\n// Get godoc\n//\n// @Summary Get\n// @Success 200,204 {object} Item \"item\"\n// @Router /get [get]\nfunc Get() {}\n\ntype Item struct{ A int }\n",
		"crlf.go": "package main\r\n\r\nfunc setup() {}\r\n\r\n//\t@Body\tjson\r\n//\t@Accept\tjson\r\n//\t@Success\t204\r\n//\t@Router\t/crlf [post]\r\nfunc C() {}\r\n",
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// gofmt adds the space in a doc comment, but not every file is gofmt'd.
	if _, stderr, _ := unswag(t, "gen", "-d", dir, "-o", filepath.Join(dir, "docs")); !strings.Contains(stderr, "op.go:14:3: //@Router: write // @Router") {
		t.Errorf("gen before migration: %s", stderr)
	}
	mustRun(t, "migrate", "swag", "-d", dir)
	op := string(read(t, filepath.Join(dir, "op.go")))
	// Tab runs vary with alignment; compare with each run as one space.
	flat := regexp.MustCompile(`\t+`).ReplaceAllString(op, " ")
	for _, want := range []string{"// @Summary List", `"one of Enums(a) maybe" enums(A,B)`, `example(Enums(a)) enums(a,b)`,
		`"IDs" collectionFormat(csv)`, `"Many" collectionFormat(multi)`, `"Tags" collectionFormat(csv)`, `// @Success 204 "done"`, "// @Router /list [post]",
		"// @Success 200 {object} Item \"item\"\n// @Success 204 \"item\"\n"} {
		if !strings.Contains(flat, want) {
			t.Errorf("op.go lacks %q:\n%s", want, op)
		}
	}
	if strings.Contains(op, "@Body") {
		t.Errorf("@Body application/json repeats @Accept json and was kept:\n%s", op)
	}
	if c := string(read(t, filepath.Join(dir, "crlf.go"))); strings.Contains(c, "\r\r") || strings.Contains(c, "@Body") {
		t.Errorf("crlf.go: %q", c)
	}
	mustRun(t, "gen", "-d", dir, "-o", filepath.Join(dir, "docs"), "-spec-only")
	// ids as a query parameter, tags as a form field encoding.
	if spec := string(read(t, filepath.Join(dir, "docs", "openapi.json"))); strings.Count(spec, `"explode": false`) != 2 {
		t.Errorf("want explode false on ids and tags only:\n%s", spec)
	}
	if out := mustRun(t, "migrate", "swag", "-d", dir); out != "" {
		t.Errorf("second migration printed changes:\n%s", out)
	}
}

// TestMigrateSwagFormatAndDirs migrates a module that holds the general
// info in one directory and the handlers in another, with
// @Query.Collection.Format multi (swag reads keys in any case): query
// arrays keep repeating, the swag-only
// line is removed, a line with trailing blanks still gets its attribute
// renamed, and -compare reports a query array whose format differs from
// the swag document's.
func TestMigrateSwagFormatAndDirs(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":          "module example.com/split\n\ngo 1.27\n",
		"cmd/svc/main.go": "package main\n\n//\t@title\tSplit\n//\t@version\t1\n//\t@Query.Collection.Format\tmulti\n\nfunc main() {}\n",
		"handlers/h.go": "package handlers\n\n// H godoc\n//\n" +
			"//\t@Param\tids\tquery\t[]string\trequired\t\"IDs\"\tEnums(A,B)  \n" +
			"//\t@Success\t204\n//\t@Router\t/h [get]\nfunc H() {}\n",
		"swagger.json": `{"swagger": "2.0", "info": {"title": "Split", "version": "1"}, "paths": {"/h": {"get": {
			"parameters": [{"name": "ids", "in": "query", "required": true, "type": "array", "collectionFormat": "csv"}],
			"responses": {"204": {"description": "No Content"}}}}}}`,
	}
	for n, c := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, n)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := filepath.Join(dir, "cmd", "svc")
	out := mustRun(t, "migrate", "swag", "-d", svc, "-dirs", filepath.Join(dir, "handlers"), "-compare", filepath.Join(dir, "swagger.json"))
	h := regexp.MustCompile(`[ \t]+`).ReplaceAllString(string(read(t, filepath.Join(dir, "handlers", "h.go"))), " ")
	if !strings.Contains(h, `query []string true "IDs" enums(A,B)`) || strings.Contains(h, "collectionFormat") {
		t.Errorf("h.go:\n%s", h)
	}
	if strings.Contains(string(read(t, filepath.Join(svc, "main.go"))), "collection") {
		t.Error("@query.collection.format was kept")
	}
	if !strings.Contains(out, "query ids required=true csv") || !strings.Contains(out, "query ids required=true multi") {
		t.Errorf("compare does not report the format change:\n%s", out)
	}
}

// TestGlobalSecurity uses swag's general @security: an operation without
// @Security inherits it, an empty @Security opts out (security: []), and an
// operation's own @Security replaces it. The page marks the inherited and
// own requirements, not the opt-out.
func TestGlobalSecurity(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/sec\n\ngo 1.27\n",
		"main.go": "package main\n\n//\t@title\tSec\n//\t@version\t1\n//\t@securityDefinitions.apikey\tKey\n//\t@in\theader\n//\t@name\tX-Key\n" +
			"//\t@securityDefinitions.basic\tBasic\n\n//\t@security\tKey\n\nfunc main() {}\n\n" +
			"// Inherit godoc\n//\n//\t@Success\t204\n//\t@Router\t/inherit [get]\nfunc Inherit() {}\n\n" +
			"// Open godoc\n//\n//\t@Security\n//\t@Success\t204\n//\t@Router\t/open [get]\nfunc Open() {}\n\n" +
			"// Own godoc\n//\n//\t@Security\tBasic\n//\t@Success\t204\n//\t@Router\t/own [get]\nfunc Own() {}\n",
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustRun(t, "gen", "-d", dir, "-o", filepath.Join(dir, "docs"))
	spec := read(t, filepath.Join(dir, "docs", "openapi.json"))
	validateOAS(t, spec)
	var doc struct {
		Security []map[string][]string
		Paths    map[string]map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(spec, &doc); err != nil {
		t.Fatal(err)
	}
	sec := func(p string) string { return string(doc.Paths[p]["get"]["security"]) }
	if len(doc.Security) != 1 || doc.Security[0]["Key"] == nil || sec("/inherit") != "" || sec("/open") != "[]" || !strings.Contains(sec("/own"), "Basic") {
		t.Errorf("global %v, inherit %q, open %q, own %q", doc.Security, sec("/inherit"), sec("/open"), sec("/own"))
	}
	// The page as the generated docs.go serves it.
	h, err := apidocs.New(spec)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	page := rec.Body.String()
	if n := strings.Count(page, `class="needs-auth"`); n != 2 {
		t.Errorf("page marks %d operations as needing auth, want 2 (inherit, own)", n)
	}
	compileClient(t, filepath.Join(dir, "docs", "openapi.json"))
}

// TestNewerGoIsAnError refuses a module that declares a Go version newer
// than the one unswag was built with, and a go.mod directive unswag cannot
// parse: gen and fmt stop instead of writing output that may be wrong.
func TestNewerGoIsAnError(t *testing.T) {
	src := "package main\n\n//\t@title\tT\n//\t@version\t1\n\nfunc main() {}\n"
	for name, gomod := range map[string]string{
		"newer go":          "module example.com/new\n\ngo 1.999\n",
		"unknown directive": "module example.com/new\n\ngo 1.27\n\nfuturedirective x\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"gen", "-d", dir, "-o", filepath.Join(dir, "docs")}, {"fmt", "-l", dir}} {
			if _, stderr, code := unswag(t, args...); code != 1 || !strings.Contains(stderr, "go.mod") {
				t.Errorf("%s: %s: exit %d, stderr %q", name, args[0], code, stderr)
			}
		}
	}
}

// TestClientForeignShapes generates a client for a document unswag gen does
// not write but the generator accepts, and runs it against a server: a
// nullable enum component (a null member is accepted), a date-time component (which must keep
// time.Time's JSON methods), references to array and map components as
// query parameters, a base64 component as a query value, and a nullable
// error body.
func TestClientForeignShapes(t *testing.T) {
	spec := `{"openapi": "3.1.0", "info": {"title": "T", "version": "1"},
	  "paths": {"/x": {"get": {"operationId": "GetX",
	    "parameters": [
	      {"name": "tags", "in": "query", "schema": {"$ref": "#/components/schemas/Tags"}},
	      {"name": "filter", "in": "query", "schema": {"$ref": "#/components/schemas/Filter"}},
	      {"name": "blob", "in": "query", "schema": {"$ref": "#/components/schemas/Blob"}},
	      {"name": "fail", "in": "query", "schema": {"type": "boolean"}},
	      {"name": "nullerr", "in": "query", "schema": {"type": "boolean"}}],
	    "responses": {
	      "200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Holder"}}}},
	      "400": {"description": "bad", "content": {"application/json": {"schema": {"anyOf": [{"$ref": "#/components/schemas/Problem"}, {"type": "null"}]}}}}}}}},
	  "components": {"schemas": {
	    "Mood": {"type": ["string", "null"], "enum": ["happy", "sad", null]},
	    "When": {"type": "string", "format": "date-time"},
	    "Tags": {"type": "array", "items": {"type": "string"}},
	    "Filter": {"type": "object", "additionalProperties": {"type": "string"}},
	    "Blob": {"type": "string", "contentEncoding": "base64"},
	    "Problem": {"type": "object", "properties": {"msg": {"type": "string"}}},
	    "Holder": {"type": "object", "properties": {"mood": {"$ref": "#/components/schemas/Mood"}, "when": {"$ref": "#/components/schemas/When"}, "query": {"type": "string"}}}
	  }}}`
	dir := t.TempDir()
	files := map[string]string{
		"openapi.json": spec,
		"go.mod":       "module example.com/foreign\n\ngo 1.27\n",
		"run_test.go": `package foreign

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"example.com/foreign/fc"
)

func TestRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("nullerr") == "true" {
			w.WriteHeader(400)
			w.Write([]byte("null"))
			return
		}
		if r.URL.Query().Get("fail") == "true" {
			w.WriteHeader(400)
			w.Write([]byte(` + "`" + `{"msg":"no"}` + "`" + `))
			return
		}
		w.Write([]byte(` + "`" + `{"mood":"happy","when":"2026-01-01T00:00:00Z","query":"` + "`" + ` + r.URL.RawQuery + ` + "`" + `"}` + "`" + `))
	}))
	defer srv.Close()
	c := fc.New(srv.URL)
	h, err := c.GetX(t.Context(), fc.GetXParams{Tags: []string{"a", "b"}, Filter: map[string]string{"k": "v"}, Blob: fc.Ptr(fc.Blob("hi"))})
	if err != nil {
		t.Fatal(err)
	}
	if *h.Query != "blob=aGk%3D&k=v&tags=a&tags=b" || h.When == nil || h.When.Year() != 2026 || *h.Mood != fc.MoodHappy {
		t.Errorf("got query %q, when %v, mood %v", *h.Query, h.When, h.Mood)
	}
	_, err = c.GetX(t.Context(), fc.GetXParams{Fail: fc.Ptr(true)})
	var apiErr *fc.APIError
	if !errors.As(err, &apiErr) {
		t.Fatal(err)
	}
	if p, ok := apiErr.Decoded.(*fc.Problem); !ok || *p.Msg != "no" || apiErr.Header.Get("Content-Type") != "application/json" {
		t.Errorf("decoded %#v, header %v", apiErr.Decoded, apiErr.Header)
	}
	// A null error body is no value, not an empty one.
	_, err = c.GetX(t.Context(), fc.GetXParams{Nullerr: fc.Ptr(true)})
	if !errors.As(err, &apiErr) || apiErr.Decoded != nil {
		t.Errorf("null error body: %v, decoded %#v", err, apiErr.Decoded)
	}
}
`,
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustRun(t, "client", "-spec", filepath.Join(dir, "openapi.json"), "-o", filepath.Join(dir, "fc"))
	models := string(read(t, filepath.Join(dir, "fc", "models.go")))
	for _, want := range []string{"type Mood string", "MoodHappy Mood = \"happy\"", "type When = time.Time", "Holder is the Holder schema"} {
		if !strings.Contains(models, want) {
			t.Errorf("models.go lacks %q:\n%s", want, models)
		}
	}
	goTest(t, dir, "./...")
}
