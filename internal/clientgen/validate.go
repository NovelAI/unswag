package clientgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/novelai/slopapi/internal/oas"
)

// Validate checks that a document stays within the OpenAPI 3.1 subset the
// generator supports, which is what `slopapi gen` writes. Anything else is
// reported with its JSON pointer instead of being dropped or turned into
// json.RawMessage.
func Validate(spec []byte) error {
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return err
	}
	// More misses a stray ] or }; a second Decode must reach EOF.
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return fmt.Errorf("data after the JSON document at offset %d", dec.InputOffset())
	}
	v := &validator{doc: doc}
	v.document()
	if len(v.errs) > 0 {
		return fmt.Errorf("unsupported OpenAPI constructs:\n  %s", strings.Join(v.errs, "\n  "))
	}
	return nil
}

type validator struct {
	doc  map[string]any
	errs []string
}

func (v *validator) bad(ptr, format string, args ...any) {
	v.errs = append(v.errs, ptr+": "+fmt.Sprintf(format, args...))
}

func esc(s string) string { return strings.NewReplacer("~", "~0", "/", "~1").Replace(s) }

func obj(x any) map[string]any { m, _ := x.(map[string]any); return m }

var schemaKeys = []string{
	"$ref", "type", "format", "contentEncoding", "contentMediaType", "description", "title",
	"properties", "required", "items", "additionalProperties", "anyOf", "enum", "default",
	"examples", "example", "minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems",
	"deprecated", "readOnly", "writeOnly", "pattern", "x-enum-varnames",
}

func (v *validator) document() {
	if ver, _ := v.doc["openapi"].(string); !openapi31.MatchString(ver) {
		v.bad("#/openapi", "want 3.1.x, got %q", v.doc["openapi"])
	}
	for _, k := range []string{"paths", "components"} {
		if x, ok := v.doc[k]; ok {
			if _, isObj := x.(map[string]any); !isObj {
				v.bad("#/"+k, "must be an object")
			}
		}
	}
	comps := obj(obj(v.doc["components"])["schemas"])
	for _, name := range oas.SortedKeys(comps) {
		v.schema("#/components/schemas/"+esc(name), comps[name])
	}
	paths := obj(v.doc["paths"])
	for _, p := range oas.SortedKeys(paths) {
		base := "#/paths/" + esc(p)
		if !strings.HasPrefix(p, "/") {
			v.bad(base, "a path must start with /")
		}
		item, ok := v.object(base, paths[p])
		if !ok {
			continue
		}
		for _, k := range oas.SortedKeys(item) {
			if !slices.Contains(oas.Methods, k) {
				v.bad(base+"/"+esc(k), "path-level %q is not supported", k)
				continue
			}
			if op, ok := v.object(base+"/"+k, item[k]); ok {
				v.operation(base+"/"+k, op)
			}
		}
	}
}

// object reports whether raw is a JSON object that is not a $ref, which
// the generator does not follow outside schemas.
func (v *validator) object(ptr string, raw any) (map[string]any, bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		v.bad(ptr, "must be an object")
		return nil, false
	}
	if _, ok := m["$ref"]; ok {
		v.bad(ptr+"/$ref", "references outside schemas are not supported")
		return nil, false
	}
	return m, true
}

var paramKeys = []string{"name", "in", "description", "required", "schema", "deprecated", "example", "examples", "explode"}

func (v *validator) operation(ptr string, op map[string]any) {
	for _, k := range []string{"servers", "callbacks"} {
		if _, ok := op[k]; ok {
			v.bad(ptr+"/"+k, "operation-level %q is not supported", k)
		}
	}
	for _, k := range []string{"parameters"} {
		if x, ok := op[k]; ok {
			if _, isArr := x.([]any); !isArr {
				v.bad(ptr+"/"+k, "must be an array")
			}
		}
	}
	params, _ := op["parameters"].([]any)
	for i, raw := range params {
		pp := fmt.Sprintf("%s/parameters/%d", ptr, i)
		p, ok := v.object(pp, raw)
		if !ok {
			continue
		}
		for _, k := range oas.SortedKeys(p) {
			if !slices.Contains(paramKeys, k) && !strings.HasPrefix(k, "x-") {
				v.bad(pp+"/"+esc(k), "parameter field %q is not supported (parameters use the default style)", k)
			}
		}
		in, _ := p["in"].(string)
		if !slices.Contains([]string{"path", "query", "header", "cookie"}, in) {
			v.bad(pp, "parameter location %q is not supported", p["in"])
		}
		if p["schema"] == nil {
			v.bad(pp, "parameter has no schema")
			continue
		}
		v.schema(pp+"/schema", p["schema"])
		if x, ok := p["explode"]; ok && (in != "query" || x != false || typeOf(v.deref(p["schema"])) != "array") {
			v.bad(pp+"/explode", "only explode: false on a query array is supported")
		}
		if !v.simple(p["schema"], in == "query") {
			v.bad(pp+"/schema", "a parameter must be a scalar, an array of scalars, or (in query) a map of scalars")
		}
	}
	if raw, ok := op["requestBody"]; ok {
		if rb, ok := v.object(ptr+"/requestBody", raw); ok {
			v.content(ptr+"/requestBody/content", rb["content"], true)
		}
	}
	resps, ok := op["responses"].(map[string]any)
	if !ok {
		v.bad(ptr+"/responses", "must be an object")
		return
	}
	for _, code := range oas.SortedKeys(resps) {
		rp := ptr + "/responses/" + esc(code)
		if !validCode(code) {
			v.bad(rp, "status %q: only explicit codes (200) and default are supported", code)
		}
		r, ok := v.object(rp, resps[code])
		if !ok {
			continue
		}
		if _, ok := r["content"]; ok {
			v.content(rp+"/content", r["content"], false)
		}
		headers := obj(r["headers"])
		for _, h := range oas.SortedKeys(headers) {
			if hd, ok := v.object(rp+"/headers/"+esc(h), headers[h]); ok {
				v.schema(rp+"/headers/"+esc(h)+"/schema", hd["schema"])
			}
		}
	}
}

// enumValues checks that each enum value fits the schema's type, since the
// client turns them into Go constants of that type.
func (v *validator) enumValues(ptr, typ string, format any, enum []any) {
	for i, x := range enum {
		if x == nil {
			continue
		}
		ok := true
		switch typ {
		case "string":
			_, ok = x.(string)
		case "boolean":
			_, ok = x.(bool)
		case "number":
			// The constant must fit float32 (format float) or float64.
			n, isNum := x.(json.Number)
			ok = isNum
			if isNum {
				bits := 64
				if format == "float" {
					bits = 32
				}
				_, err := strconv.ParseFloat(n.String(), bits)
				ok = err == nil
			}
		case "integer":
			// The constant must fit int32, uint64, or int64 (int and
			// int64 formats; int may be 32 bits wide, but a constant that
			// fits int64 is what a 64-bit build needs).
			n, isNum := x.(json.Number)
			ok = isNum
			if isNum {
				var err error
				switch format {
				case "uint64":
					_, err = strconv.ParseUint(n.String(), 10, 64)
				case "int32":
					_, err = strconv.ParseInt(n.String(), 10, 32)
				default:
					_, err = strconv.ParseInt(n.String(), 10, 64)
				}
				ok = err == nil
			}
		}
		if !ok {
			v.bad(fmt.Sprintf("%s/%d", ptr, i), "enum value %v does not fit type %s", x, typ)
		}
	}
}

var openapi31 = regexp.MustCompile(`^3\.1\.[0-9]+$`)

func validCode(c string) bool {
	if c == "default" {
		return true
	}
	return len(c) == 3 && strings.Trim(c, "0123456789") == "" && c[0] >= '1' && c[0] <= '5'
}

// content checks a content map. A request body (request true) is sent as
// JSON, as a form whose fields are scalars, files or arrays of them, or as
// raw text or bytes.
func (v *validator) content(ptr string, raw any, request bool) {
	c, ok := raw.(map[string]any)
	if !ok || len(c) == 0 {
		v.bad(ptr, "content has no media types")
		return
	}
	// The client sends JSON when the body offers it, so the other media
	// types of such a body are not checked.
	hasJSON := slices.ContainsFunc(oas.SortedKeys(c), func(m string) bool { return m == "application/json" || strings.HasSuffix(m, "+json") })
	for _, m := range oas.SortedKeys(c) {
		mp := ptr + "/" + esc(m)
		mt, ok := v.object(mp, c[m])
		if !ok {
			continue
		}
		form := m == "application/x-www-form-urlencoded" || m == "multipart/form-data"
		for _, k := range oas.SortedKeys(mt) {
			if k != "schema" && !(k == "encoding" && request && form) {
				v.bad(mp+"/"+esc(k), "%q is not supported", k)
			}
		}
		if enc, ok := mt["encoding"]; ok {
			encs, isObj := enc.(map[string]any)
			if !isObj {
				v.bad(mp+"/encoding", "must be an object")
			}
			for _, k := range oas.SortedKeys(encs) {
				e, _ := encs[k].(map[string]any)
				if len(e) != 2 || e["style"] != "form" || e["explode"] != false || typeOf(v.deref(obj(v.deref(mt["schema"])["properties"])[k])) != "array" {
					v.bad(mp+"/encoding/"+esc(k), "only {style: form, explode: false} on an array field is supported")
				}
			}
		}
		s, ok := mt["schema"]
		if !ok {
			if request {
				v.bad(mp, "a request body needs a schema")
			}
			continue
		}
		v.schema(mp+"/schema", s)
		if !request || (hasJSON && !(m == "application/json" || strings.HasSuffix(m, "+json"))) {
			continue
		}
		switch {
		case m == "application/json" || strings.HasSuffix(m, "+json"):
		case m == "application/x-www-form-urlencoded" || m == "multipart/form-data":
			t := v.deref(s)
			props := obj(t["properties"])
			if len(props) == 0 {
				v.bad(mp+"/schema", "a form body must be an object with properties")
			}
			for _, k := range oas.SortedKeys(props) {
				if !v.simple(props[k], false) {
					v.bad(mp+"/schema/properties/"+esc(k), "a form field must be a scalar, a file, or an array of them")
				}
			}
		default:
			if t := v.deref(s); typeOf(t) != "string" {
				v.bad(mp+"/schema", "a %s body must be a string or binary schema; only JSON and form bodies carry objects", m)
			}
		}
	}
}

// deref follows local schema references.
func (v *validator) deref(raw any) map[string]any {
	// Iterative with a bound: a cycle of references or anyOf members
	// ends the walk instead of the stack.
	s := obj(raw)
	for range 32 {
		if ref, ok := s["$ref"].(string); ok {
			name, _ := strings.CutPrefix(ref, "#/components/schemas/")
			s = obj(obj(obj(v.doc["components"])["schemas"])[name])
			continue
		}
		alts, ok := s["anyOf"].([]any)
		if !ok {
			return s
		}
		next := map[string]any(nil)
		for _, a := range alts {
			if typeOf(obj(a)) != "null" {
				next = obj(a)
				break
			}
		}
		if next == nil {
			return s
		}
		s = next
	}
	return map[string]any{} // a cycle: no type
}

func scalarType(t map[string]any) bool {
	switch typeOf(t) {
	case "string", "integer", "number", "boolean":
		return true
	}
	return false
}

// typeOf returns the single non-null type of a schema, or "".
func typeOf(s map[string]any) string {
	switch t := s["type"].(type) {
	case string:
		return t
	case []any:
		for _, x := range t {
			if x != "null" {
				return fmt.Sprint(x)
			}
		}
		return "null"
	}
	return ""
}

// simple reports whether a schema is a scalar, an array of scalars, or,
// when maps is true, a map of scalars: the values that fit in a query,
// path, header, cookie or form field.
func (v *validator) simple(raw any, maps bool) bool {
	t := v.deref(raw)
	switch typeOf(t) {
	case "string", "integer", "number", "boolean":
		return true
	case "array":
		return scalarType(v.deref(t["items"]))
	case "object":
		// Map values must be scalars: each key becomes one query value.
		if !maps || t["properties"] != nil || t["additionalProperties"] == nil {
			return false
		}
		return scalarType(v.deref(t["additionalProperties"]))
	}
	return false
}

func (v *validator) schema(ptr string, raw any) {
	s, ok := raw.(map[string]any)
	if !ok {
		v.bad(ptr, "a schema must be an object")
		return
	}
	for _, k := range oas.SortedKeys(s) {
		if !slices.Contains(schemaKeys, k) && !strings.HasPrefix(k, "x-") {
			v.bad(ptr+"/"+esc(k), "keyword %q is not supported", k)
		}
	}
	if _, ok := s["properties"]; ok && typeOf(s) != "object" {
		v.bad(ptr, "a schema with properties needs type: object")
	}
	if _, ok := s["enum"]; ok {
		// The client makes Go constants of enum values, so the schema's Go
		// type must be able to hold constants: not time.Time, []byte or
		// json.RawMessage.
		t := v.deref(s)
		switch typeOf(t) {
		case "integer", "number", "boolean":
		case "string":
			if t["format"] == "date-time" || t["format"] == "binary" || t["format"] == "byte" || t["contentEncoding"] != nil || t["contentMediaType"] != nil {
				v.bad(ptr+"/enum", "enum is supported on plain strings, numbers and booleans only")
			}
		default:
			v.bad(ptr+"/enum", "enum is supported on plain strings, numbers and booleans only")
		}
	}
	if ref, ok := s["$ref"].(string); ok {
		name, local := strings.CutPrefix(ref, "#/components/schemas/")
		if !local {
			v.bad(ptr+"/$ref", "only local #/components/schemas/ references are supported, got %q", ref)
		} else if _, ok := obj(obj(v.doc["components"])["schemas"])[name]; !ok {
			v.bad(ptr+"/$ref", "no schema %q", name)
		}
	}
	if t, ok := s["type"].([]any); ok {
		nonNull := 0
		for _, x := range t {
			if x != "null" {
				nonNull++
			}
		}
		if nonNull > 1 {
			v.bad(ptr+"/type", "more than one non-null type is not supported")
		}
	}
	if alts, ok := s["anyOf"].([]any); ok {
		nulls := 0
		for _, a := range alts {
			if t, _ := obj(a)["type"].(string); t == "null" {
				nulls++
			} else if tt, ok := obj(a)["type"].([]any); ok && len(tt) == 1 && tt[0] == "null" {
				nulls++
			}
		}
		if len(alts) != 2 || nulls != 1 {
			v.bad(ptr+"/anyOf", "only anyOf [X, {type: null}] (a nullable X) is supported")
		}
		for i, a := range alts {
			v.schema(fmt.Sprintf("%s/anyOf/%d", ptr, i), a)
		}
	}
	props := obj(s["properties"])
	for _, k := range oas.SortedKeys(props) {
		// A Go struct tag carries the name: it cannot be empty or hold a
		// comma, quote, backslash or backtick.
		if k == "" || strings.ContainsAny(k, ",\"'\\`") {
			v.bad(ptr+"/properties/"+esc(k), "property name %q cannot be a Go struct tag name", k)
		}
		v.schema(ptr+"/properties/"+esc(k), props[k])
	}
	if s["properties"] != nil && s["additionalProperties"] != nil {
		v.bad(ptr, "properties together with additionalProperties is not supported")
	}
	if t, ok := s["type"]; ok && t == nil {
		v.bad(ptr+"/type", "type must be a string or an array of strings")
	}
	if enum, ok := s["enum"].([]any); ok {
		v.enumValues(ptr+"/enum", typeOf(v.deref(s)), s["format"], enum)
	}
	if items, ok := s["items"]; ok {
		v.schema(ptr+"/items", items)
	}
	if ap, ok := s["additionalProperties"]; ok {
		v.additional(ptr+"/additionalProperties", ap)
	}
}

func (v *validator) additional(ptr string, raw any) {
	switch ap := raw.(type) {
	case bool:
		v.bad(ptr, "boolean additionalProperties is not supported")
	default:
		v.schema(ptr, ap)
	}
}
