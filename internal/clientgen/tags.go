package clientgen

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

// KeepTags returns spec, an OpenAPI 3.1 or Swagger 2.0 document, with only
// the operations that have at least one of tags, and only the component
// schemas (or definitions) those operations reach.
func KeepTags(spec []byte, tags []string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	paths := obj(doc["paths"])
	for p, raw := range paths {
		item := obj(raw)
		for m, op := range item {
			if !slices.Contains([]string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}, m) {
				continue
			}
			if !slices.ContainsFunc(strsOf(obj(op)["tags"]), func(t string) bool { return slices.Contains(tags, t) }) {
				delete(item, m)
			}
		}
		if !slices.ContainsFunc([]string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}, func(m string) bool { return item[m] != nil }) {
			delete(paths, p)
		}
	}
	// Keep the schemas reachable from the remaining paths.
	schemas, prefix := obj(obj(doc["components"])["schemas"]), "#/components/schemas/"
	if defs := obj(doc["definitions"]); defs != nil {
		schemas, prefix = defs, "#/definitions/"
	}
	keep := map[string]bool{}
	var visit func(x any)
	visit = func(x any) {
		switch x := x.(type) {
		case map[string]any:
			if ref, ok := x["$ref"].(string); ok {
				if name, ok := strings.CutPrefix(ref, prefix); ok && !keep[name] {
					keep[name] = true
					visit(schemas[name])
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
	// Swagger 2.0 parameters and responses used by reference can use
	// definitions too.
	visit(doc["parameters"])
	visit(doc["responses"])
	for name := range schemas {
		if !keep[name] {
			delete(schemas, name)
		}
	}
	return json.Marshal(doc)
}

func strsOf(x any) []string {
	var out []string
	for _, v := range arrOf(x) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func arrOf(x any) []any { a, _ := x.([]any); return a }
