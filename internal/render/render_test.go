package render

import (
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/novelai/slopapi/internal/oas"
)

// TestAppJS runs the Node tests for app.js's request building, examples and
// schema helpers. It is skipped when node is not installed.
func TestAppJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	out, err := exec.Command(node, "--test", "assets/app.test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// TestPage renders keys that collapse to the same HTML id and schemas
// without direct properties, and checks that ids are unique, links point at
// them, and the no-JavaScript page still shows map and array contents.
func TestPage(t *testing.T) {
	op := func(id string) *oas.Operation {
		return &oas.Operation{OperationID: id, Responses: map[string]*oas.Response{"200": {Description: "ok"}}}
	}
	inline := &oas.Schema{Type: oas.Types{"object"}, Properties: &oas.Properties{}}
	inline.Properties.Set("deepField", &oas.Schema{Type: oas.Types{"string"}})
	doc := &oas.Document{
		Info:  oas.Info{Title: "T", Version: "1"},
		Paths: oas.Paths{"/a": {Get: op("find/pet")}, "/b": {Get: op("find-pet")}},
		Components: &oas.Components{Schemas: map[string]*oas.Schema{
			"a.b":   {Type: oas.Types{"object"}, AdditionalProperties: inline},
			"a-b":   {Type: oas.Types{"array"}, Items: inline},
			"Other": {Type: oas.Types{"string"}},
		}},
	}
	files, err := Render(doc, "docs")
	if err != nil {
		t.Fatal(err)
	}
	page := string(files["index.html"])
	ids := map[string]int{}
	for _, m := range regexp.MustCompile(` id="([^"]+)"`).FindAllStringSubmatch(page, -1) {
		ids[m[1]]++
	}
	for id, n := range ids {
		if n > 1 {
			t.Errorf("id %q appears %d times", id, n)
		}
	}
	for _, m := range regexp.MustCompile(`href="#([^"]+)"`).FindAllStringSubmatch(page, -1) {
		if ids[m[1]] == 0 && m[1] != "top" {
			t.Errorf("link to missing id %q", m[1])
		}
	}
	if n := strings.Count(page, "deepField"); n != 2 {
		t.Errorf("inline object inside a map and an array shown %d times, want 2", n)
	}
}

// TestPageValues checks that nested inline objects, constraint values and
// untagged operations render the way app.js renders them.
func TestPageValues(t *testing.T) {
	inner := &oas.Schema{Type: oas.Types{"object"}, Properties: &oas.Properties{}}
	inner.Properties.Set("nestedField", &oas.Schema{Type: oas.Types{"string"}})
	props := &oas.Properties{}
	props.Set("grid", &oas.Schema{Type: oas.Types{"array"}, Items: &oas.Schema{Type: oas.Types{"array"}, Items: inner}})
	props.Set("mood", &oas.Schema{Type: oas.Types{"string", "null"}, Enum: []any{"a", nil}})
	props.Set("ids", &oas.Schema{Type: oas.Types{"array"}, Items: &oas.Schema{Type: oas.Types{"integer"}}, Default: []any{json.Number("1"), json.Number("2")}})
	tagged := &oas.Operation{OperationID: "Tagged", Tags: []string{"Other"}, Responses: map[string]*oas.Response{"200": {Description: "ok"}}}
	// A body that is an array of enumerated strings shows its values without
	// JavaScript.
	states := &oas.Schema{Type: oas.Types{"array"}, Items: &oas.Schema{Type: oas.Types{"string"}, Enum: []any{"alpha", "gamma"}}}
	plain := &oas.Operation{OperationID: "Plain", Responses: map[string]*oas.Response{"200": {Description: "ok"}},
		RequestBody: &oas.RequestBody{Content: map[string]*oas.MediaType{"application/json": {Schema: states}}}}
	doc := &oas.Document{
		Info:       oas.Info{Title: "T", Version: "1"},
		Paths:      oas.Paths{"/a": {Get: tagged}, "/b": {Get: plain}},
		Components: &oas.Components{Schemas: map[string]*oas.Schema{"M": {Type: oas.Types{"object"}, Properties: props}}},
	}
	files, err := Render(doc, "docs")
	if err != nil {
		t.Fatal(err)
	}
	page := string(files["index.html"])
	for _, want := range []string{"nestedField", "<code>null</code>", "<code>[1,2]</code>", ">Other</a>", ">Untagged</a>", "gamma"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "&lt;nil&gt;") || strings.Contains(page, "[1 2]") {
		t.Error("page shows Go syntax for a value")
	}
}
