package clientgen

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/novelai/slopapi/internal/jsontree"
)

// KeepTags returns a jsontree.KeepOp that keeps the operations with at least
// one of tags. It reads only an operation's tags, so a dropped operation is
// never built.
func KeepTags(tags []string) jsontree.KeepOp {
	return func(raw []byte) bool {
		var op struct {
			Tags []string `json:"tags"`
		}
		_ = json.Unmarshal(raw, &op)
		return slices.ContainsFunc(op.Tags, func(t string) bool { return slices.Contains(tags, t) })
	}
}

// PruneSchemas removes the path items left without operations, and the
// component schemas (or Swagger 2.0 definitions) that no remaining
// operation reaches.
func PruneSchemas(t *jsontree.Tree) {
	doc := t.Root
	paths := obj(doc["paths"])
	for p, raw := range paths {
		item := obj(raw)
		// A path item that refers elsewhere has no operations of its own;
		// it stays for the later steps to report.
		if item["$ref"] == nil && !slices.ContainsFunc([]string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}, func(m string) bool { return item[m] != nil }) {
			delete(paths, p)
		}
	}
	schemas, prefix := obj(obj(doc["components"])["schemas"]), "#/components/schemas/"
	if defs := obj(doc["definitions"]); defs != nil {
		schemas, prefix = defs, "#/definitions/"
	}
	keep := map[string]bool{}
	seenGlobal := map[string]bool{}
	var visit func(x any)
	visit = func(x any) {
		switch x := x.(type) {
		case map[string]any:
			if ref, ok := x["$ref"].(string); ok {
				if name, ok := strings.CutPrefix(ref, prefix); ok && !keep[name] {
					keep[name] = true
					visit(schemas[name])
				}
				// Swagger 2.0 global parameters and responses used by
				// reference can use definitions too.
				for _, g := range []string{"parameters", "responses"} {
					if name, ok := strings.CutPrefix(ref, "#/"+g+"/"); ok && !seenGlobal[ref] {
						seenGlobal[ref] = true
						visit(obj(doc[g])[name])
					}
				}
			}
			for _, v := range x {
				visit(v)
			}
		case []any:
			for _, v := range x {
				visit(v)
			}
		}
	}
	visit(doc["paths"])
	for name := range schemas {
		if !keep[name] {
			delete(schemas, name)
		}
	}
}
