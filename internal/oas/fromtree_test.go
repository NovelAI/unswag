package oas

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/novelai/slopapi/internal/jsontree"
)

// TestFromTreeMatchesDecode builds every golden OpenAPI document both ways,
// from the parsed tree and with Decode, and requires the same Document,
// property order included.
func TestFromTreeMatchesDecode(t *testing.T) {
	files, _ := filepath.Glob("../../testdata/projects/*/want/openapi.json")
	more, _ := filepath.Glob("../../testdata/projects/*/want/docs/openapi.json")
	files = append(files, more...)
	if len(files) < 5 {
		t.Fatalf("found %d golden documents", len(files))
	}
	// Null fields are absent to both.
	nulls := `{"openapi": "3.1.0", "info": {"title": "T", "version": "1", "description": null}, "tags": null, "servers": null,
	  "paths": {"/x": {"summary": null, "get": {"tags": null, "summary": null, "deprecated": null, "parameters": null,
	    "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "required": null,
	      "properties": {"a": {"type": "integer", "minimum": null, "maxLength": null, "format": null}}}}}}}}}}}`
	files = append(files, "inline:"+nulls)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if v, ok := strings.CutPrefix(f, "inline:"); ok {
			data, err, f = []byte(v), nil, "document with nulls"
		}
		if err != nil {
			t.Fatal(err)
		}
		want, err := Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := jsontree.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		got, err := FromTree(tree)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if !reflect.DeepEqual(got, want) {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(want)
			t.Errorf("%s: FromTree and Decode differ\n%s\n%s", f, a, b)
		}
	}
}

// TestParseLikeEncodingJSON: a repeated key keeps its last value (and its
// first position in properties), and invalid UTF-8 becomes U+FFFD.
func TestParseLikeEncodingJSON(t *testing.T) {
	tree, err := jsontree.Parse([]byte("{\"a\": 1, \"a\": 2, \"s\": \"x\xffy\", \"properties\": {\"b\": 1, \"c\": 2, \"b\": 3}}"))
	if err != nil {
		t.Fatal(err)
	}
	props := tree.Root["properties"].(map[string]any)
	if tree.Root["a"] != json.Number("2") || tree.Root["s"] != "x\uFFFDy" || !reflect.DeepEqual(tree.Keys(props), []string{"b", "c"}) || props["b"] != json.Number("3") {
		t.Errorf("got %v, keys %v", tree.Root, tree.Keys(props))
	}
}
