package clientgen

import (
	"slices"
	"strings"

	"github.com/novelai/slopapi/internal/jsontree"
)

// KeepTags removes from t the operations that have none of tags, then the
// path items left without operations and the component schemas (or
// Swagger 2.0 definitions) and global parameters and responses that no
// remaining operation reaches. It works on OpenAPI 3.1 and Swagger 2.0
// documents alike.
func KeepTags(t *jsontree.Tree, tags []string) {
	for _, raw := range obj(t.Root["paths"]) {
		item := obj(raw)
		for _, m := range []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"} {
			if op := obj(item[m]); op != nil && !slices.ContainsFunc(strsOf(op["tags"]), func(t string) bool { return slices.Contains(tags, t) }) {
				delete(item, m)
			}
		}
	}
	pruneSchemas(t)
}

// pruneSchemas removes the path items left without operations, and the
// component schemas (or Swagger 2.0 definitions) that no remaining
// operation reaches.
func pruneSchemas(t *jsontree.Tree) {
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

func strsOf(x any) []string {
	var out []string
	a, _ := x.([]any)
	for _, v := range a {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
