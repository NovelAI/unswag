package swagger2

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// IsSwagger2 reports whether spec is a Swagger 2.0 document: a JSON object
// whose "swagger" field is "2.0".
func IsSwagger2(spec []byte) bool {
	var head struct {
		Swagger string `json:"swagger"`
	}
	return json.Unmarshal(spec, &head) == nil && head.Swagger == "2.0"
}

// Upgrade returns the OpenAPI 3.1 form of a Swagger 2.0 document, for the
// client generator. It covers what client generation reads:
//
//   - host, basePath and schemes become servers;
//   - definitions, and global parameters and responses referenced with
//     $ref, become components or are inlined;
//   - a body parameter becomes the request body under each consumes type,
//     formData parameters an object body (multipart when a field is a
//     file), and other parameters keep their location;
//   - collectionFormat csv on a query or formData array becomes explode
//     false; multi is the default; csv is the only format of a path or
//     header array;
//   - a response schema is written under each produces type, and a file
//     response is binary;
//   - x-nullable becomes a null type, format byte base64, type file and
//     format binary a binary string, example examples, allOf an object
//     with the members' properties merged;
//   - securityDefinitions become security schemes.
//
// What has no OpenAPI 3.1 equivalent the generator reads is an error naming
// its JSON pointer in the Swagger 2.0 document: collection formats other
// than csv and multi, discriminator, and references outside the document.
func Upgrade(spec []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, fmt.Errorf("data after the JSON document at offset %d", dec.InputOffset())
	}
	u := &upgrader{doc: doc}
	out := u.document()
	if len(u.errs) > 0 {
		return nil, errors.Join(u.errs...)
	}
	return marshal(out)
}

type upgrader struct {
	doc  map[string]any
	errs []error
}

func (u *upgrader) bad(ptr, format string, args ...any) {
	u.errs = append(u.errs, fmt.Errorf("%s: %s", ptr, fmt.Sprintf(format, args...)))
}

func obj(x any) map[string]any { m, _ := x.(map[string]any); return m }

func strs(x any) []string {
	var out []string
	for _, v := range arr(x) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func arr(x any) []any { a, _ := x.([]any); return a }

// sortedKeys returns the keys of m in order.
func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (u *upgrader) document() map[string]any {
	out := map[string]any{"openapi": "3.1.0", "info": u.doc["info"]}
	for _, k := range []string{"tags", "externalDocs", "security"} {
		if v, ok := u.doc[k]; ok {
			out[k] = v
		}
	}
	for k, v := range u.doc {
		if strings.HasPrefix(k, "x-") {
			out[k] = v
		}
	}
	if servers := u.servers(); len(servers) > 0 {
		out["servers"] = servers
	}
	components := map[string]any{}
	if defs := obj(u.doc["definitions"]); len(defs) > 0 {
		schemas := map[string]any{}
		for _, name := range sortedKeys(defs) {
			schemas[name] = u.schema("#/definitions/"+esc(name), defs[name])
		}
		components["schemas"] = schemas
	}
	if sec := obj(u.doc["securityDefinitions"]); len(sec) > 0 {
		schemes := map[string]any{}
		for _, name := range sortedKeys(sec) {
			if s := u.securityScheme("#/securityDefinitions/"+esc(name), obj(sec[name])); s != nil {
				schemes[name] = s
			}
		}
		components["securitySchemes"] = schemes
	}
	if len(components) > 0 {
		out["components"] = components
	}
	paths := map[string]any{}
	for _, p := range sortedKeys(obj(u.doc["paths"])) {
		pp := "#/paths/" + esc(p)
		item := obj(obj(u.doc["paths"])[p])
		if ref, ok := item["$ref"]; ok {
			u.bad(pp+"/$ref", "path item references are not supported, got %v", ref)
			continue
		}
		shared := arr(item["parameters"])
		outItem := map[string]any{}
		for _, m := range []string{"get", "put", "post", "delete", "options", "head", "patch"} {
			if op := obj(item[m]); op != nil {
				o := u.operation(pp+"/"+m, op, shared)
				if o["operationId"] == nil {
					o["operationId"] = defaultID(m, p)
				}
				outItem[m] = o
			}
		}
		paths[p] = outItem
	}
	out["paths"] = paths
	return out
}

func (u *upgrader) servers() []any {
	host, _ := u.doc["host"].(string)
	base, _ := u.doc["basePath"].(string)
	if host == "" {
		if base == "" {
			return nil
		}
		return []any{map[string]any{"url": base}}
	}
	schemes := strs(u.doc["schemes"])
	if len(schemes) == 0 {
		schemes = []string{"https"}
	}
	var out []any
	for _, s := range schemes {
		out = append(out, map[string]any{"url": s + "://" + host + base})
	}
	return out
}

func (u *upgrader) securityScheme(ptr string, s map[string]any) map[string]any {
	out := map[string]any{}
	if d, ok := s["description"]; ok {
		out["description"] = d
	}
	switch s["type"] {
	case "apiKey":
		out["type"], out["name"], out["in"] = "apiKey", s["name"], s["in"]
	case "basic":
		out["type"], out["scheme"] = "http", "basic"
	case "oauth2":
		flow, _ := s["flow"].(string)
		name := map[string]string{"implicit": "implicit", "password": "password", "application": "clientCredentials", "accessCode": "authorizationCode"}[flow]
		if name == "" {
			u.bad(ptr+"/flow", "unknown OAuth2 flow %q", flow)
			return nil
		}
		f := map[string]any{"scopes": obj(s["scopes"])}
		if f["scopes"] == nil {
			f["scopes"] = map[string]any{}
		}
		if v, ok := s["authorizationUrl"]; ok {
			f["authorizationUrl"] = v
		}
		if v, ok := s["tokenUrl"]; ok {
			f["tokenUrl"] = v
		}
		out["type"], out["flows"] = "oauth2", map[string]any{name: f}
	default:
		u.bad(ptr+"/type", "unknown security scheme type %v", s["type"])
		return nil
	}
	return out
}

// param resolves a #/parameters/ reference.
func (u *upgrader) param(ptr string, raw any) (map[string]any, string) {
	p := obj(raw)
	ref, ok := p["$ref"].(string)
	if !ok {
		return p, ptr
	}
	name, local := strings.CutPrefix(ref, "#/parameters/")
	target := obj(obj(u.doc["parameters"])[name])
	if !local || target == nil {
		u.bad(ptr+"/$ref", "no parameter %q", ref)
		return nil, ptr
	}
	return target, "#/parameters/" + esc(name)
}

func (u *upgrader) operation(ptr string, op map[string]any, shared []any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"tags", "summary", "description", "operationId", "deprecated", "security", "externalDocs"} {
		if v, ok := op[k]; ok {
			out[k] = v
		}
	}
	consumes := strs(op["consumes"])
	if _, ok := op["consumes"]; !ok {
		consumes = strs(u.doc["consumes"])
	}
	if len(consumes) == 0 {
		consumes = []string{"application/json"}
	}
	produces := strs(op["produces"])
	if _, ok := op["produces"]; !ok {
		produces = strs(u.doc["produces"])
	}
	if len(produces) == 0 {
		produces = []string{"application/json"}
	}

	// Operation parameters override path-level ones with the same name and
	// location.
	type entry struct {
		p   map[string]any
		ptr string
	}
	var params []entry
	add := func(base string, list []any) {
		for i, raw := range list {
			p, pptr := u.param(fmt.Sprintf("%s/%d", base, i), raw)
			if p == nil {
				continue
			}
			key := fmt.Sprint(p["in"], " ", p["name"])
			idx := slices.IndexFunc(params, func(e entry) bool { return fmt.Sprint(e.p["in"], " ", e.p["name"]) == key })
			if idx >= 0 {
				params[idx] = entry{p, pptr}
			} else {
				params = append(params, entry{p, pptr})
			}
		}
	}
	add(strings.TrimSuffix(ptr, "/"+lastToken(ptr))+"/parameters", shared)
	add(ptr+"/parameters", arr(op["parameters"]))

	var outParams []any
	var form []entry
	for _, e := range params {
		switch e.p["in"] {
		case "body":
			body := map[string]any{"content": map[string]any{}}
			schema := u.schema(e.ptr+"/schema", e.p["schema"])
			for _, m := range consumes {
				body["content"].(map[string]any)[m] = map[string]any{"schema": schema}
			}
			if v, ok := e.p["description"]; ok {
				body["description"] = v
			}
			if v, ok := e.p["required"]; ok {
				body["required"] = v
			}
			if n, ok := e.p["name"].(string); ok {
				body["x-codegen-request-body-name"] = n
			}
			out["requestBody"] = body
		case "formData":
			form = append(form, e)
		case "path", "query", "header":
			outParams = append(outParams, u.parameter(e.ptr, e.p))
		default:
			u.bad(e.ptr+"/in", "unknown parameter location %v", e.p["in"])
		}
	}
	if len(form) > 0 {
		props := map[string]any{}
		var order []string
		var required []any
		encoding := map[string]any{}
		multipart := slices.ContainsFunc(consumes, func(m string) bool { return strings.HasPrefix(m, "multipart/form-data") })
		for _, e := range form {
			name, _ := e.p["name"].(string)
			s := u.simpleSchema(e.ptr, e.p)
			if e.p["type"] == "file" {
				multipart = true
			}
			if d, ok := e.p["description"]; ok {
				s["description"] = d
			}
			props[name] = s
			order = append(order, name)
			if e.p["required"] == true {
				required = append(required, name)
			}
			if e.p["type"] == "array" {
				switch cf, _ := e.p["collectionFormat"].(string); cf {
				case "", "csv":
					encoding[name] = map[string]any{"style": "form", "explode": false}
				case "multi":
				default:
					u.bad(e.ptr+"/collectionFormat", "collectionFormat %s is not supported (csv or multi)", cf)
				}
			}
		}
		schema := map[string]any{"type": "object", "properties": orderedProps(order, props)}
		if len(required) > 0 {
			schema["required"] = required
		}
		mt := "application/x-www-form-urlencoded"
		if multipart {
			mt = "multipart/form-data"
		}
		media := map[string]any{"schema": schema}
		if len(encoding) > 0 {
			media["encoding"] = encoding
		}
		if out["requestBody"] != nil {
			u.bad(ptr+"/parameters", "an operation cannot have both a body parameter and formData parameters")
		}
		out["requestBody"] = map[string]any{"content": map[string]any{mt: media}, "required": len(required) > 0}
	}
	if len(outParams) > 0 {
		out["parameters"] = outParams
	}

	responses := map[string]any{}
	for _, code := range sortedKeys(obj(op["responses"])) {
		rp := ptr + "/responses/" + esc(code)
		if strings.HasPrefix(code, "x-") {
			continue
		}
		r := obj(obj(op["responses"])[code])
		if ref, ok := r["$ref"].(string); ok {
			name, local := strings.CutPrefix(ref, "#/responses/")
			target := obj(obj(u.doc["responses"])[name])
			if !local || target == nil {
				u.bad(rp+"/$ref", "no response %q", ref)
				continue
			}
			r, rp = target, "#/responses/"+esc(name)
		}
		resp := map[string]any{"description": r["description"]}
		if resp["description"] == nil {
			resp["description"] = ""
		}
		if raw, ok := r["schema"]; ok {
			var schema map[string]any
			if obj(raw)["type"] == "file" {
				schema = map[string]any{"type": "string", "contentMediaType": "application/octet-stream"}
			} else {
				schema = u.schema(rp+"/schema", raw)
			}
			content := map[string]any{}
			for _, m := range produces {
				content[m] = map[string]any{"schema": schema}
			}
			resp["content"] = content
		}
		if hs := obj(r["headers"]); len(hs) > 0 {
			headers := map[string]any{}
			for _, name := range sortedKeys(hs) {
				h := obj(hs[name])
				hdr := map[string]any{"schema": u.simpleSchema(rp+"/headers/"+esc(name), h)}
				if d, ok := h["description"]; ok {
					hdr["description"] = d
				}
				headers[name] = hdr
			}
			resp["headers"] = headers
		}
		for k, v := range r {
			if strings.HasPrefix(k, "x-") {
				resp[k] = v
			}
		}
		responses[code] = resp
	}
	out["responses"] = responses
	return out
}

// defaultID names an operation without operationId after its method and
// path, as go-swagger does: GET /pets/{id} is get_pets_id, which the client
// generator writes as GetPetsID.
func defaultID(method, path string) string {
	parts := []string{method}
	for _, seg := range strings.FieldsFunc(path, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	}) {
		parts = append(parts, seg)
	}
	return strings.Join(parts, "_")
}

func lastToken(ptr string) string {
	i := strings.LastIndexByte(ptr, '/')
	return ptr[i+1:]
}

// parameter converts a path, query or header parameter.
func (u *upgrader) parameter(ptr string, p map[string]any) map[string]any {
	out := map[string]any{"name": p["name"], "in": p["in"], "schema": u.simpleSchema(ptr, p)}
	for _, k := range []string{"description", "required", "deprecated"} {
		if v, ok := p[k]; ok {
			out[k] = v
		}
	}
	if p["in"] == "path" {
		out["required"] = true
	}
	if p["type"] == "array" {
		cf, _ := p["collectionFormat"].(string)
		switch {
		case cf == "multi" && p["in"] == "query":
		case cf == "" || cf == "csv":
			// csv is Swagger 2.0's default and OpenAPI's simple style for
			// a path or header; a query array needs explode false.
			if p["in"] == "query" {
				out["explode"] = false
			}
		default:
			u.bad(ptr+"/collectionFormat", "collectionFormat %s is not supported here (csv, or multi in a query)", cf)
		}
	}
	if v, ok := p["x-example"]; ok {
		out["example"] = v
	}
	return out
}

// simpleSchema converts the type, format, items and validations of a
// non-body parameter, a header or an items object into a schema.
func (u *upgrader) simpleSchema(ptr string, p map[string]any) map[string]any {
	s := map[string]any{}
	for _, k := range []string{"type", "format", "default", "enum", "minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems", "pattern", "x-enum-varnames"} {
		if v, ok := p[k]; ok {
			s[k] = v
		}
	}
	if items, ok := p["items"]; ok {
		s["items"] = u.simpleSchema(ptr+"/items", obj(items))
	}
	if p["type"] == "file" {
		s["type"], s["contentMediaType"] = "string", "application/octet-stream"
	}
	fixFormat(s)
	if p["x-nullable"] == true {
		nullType(s)
	}
	return s
}

// fixFormat turns Swagger 2.0 string formats into their OpenAPI 3.1 form.
func fixFormat(s map[string]any) {
	if s["type"] != "string" {
		return
	}
	switch s["format"] {
	case "byte":
		delete(s, "format")
		s["contentEncoding"] = "base64"
	case "binary":
		delete(s, "format")
		s["contentMediaType"] = "application/octet-stream"
	}
}

func nullType(s map[string]any) {
	if t, ok := s["type"].(string); ok {
		s["type"] = []any{t, "null"}
		if e := arr(s["enum"]); e != nil && !slices.Contains(e, any(nil)) {
			s["enum"] = append(slices.Clone(e), nil)
		}
	}
}

var schemaCopy = []string{
	"title", "description", "format", "default", "enum", "minimum", "maximum", "exclusiveMinimum",
	"exclusiveMaximum", "minLength", "maxLength", "minItems", "maxItems", "pattern", "readOnly",
	"required", "x-enum-varnames",
}

// schema converts a Swagger 2.0 schema object.
func (u *upgrader) schema(ptr string, raw any) map[string]any {
	s := obj(raw)
	if s == nil {
		u.bad(ptr, "a schema must be an object")
		return map[string]any{}
	}
	if _, ok := s["discriminator"]; ok {
		u.bad(ptr+"/discriminator", "discriminator is not supported")
	}
	if ref, ok := s["$ref"].(string); ok {
		name, local := strings.CutPrefix(ref, "#/definitions/")
		if !local || obj(u.doc["definitions"])[name] == nil {
			u.bad(ptr+"/$ref", "no definition %q", ref)
			return map[string]any{}
		}
		out := map[string]any{"$ref": "#/components/schemas/" + name}
		if s["x-nullable"] == true {
			return map[string]any{"anyOf": []any{out, map[string]any{"type": "null"}}}
		}
		return out
	}
	if members := arr(s["allOf"]); members != nil {
		return u.allOf(ptr, s, members)
	}
	out := map[string]any{}
	for _, k := range schemaCopy {
		if v, ok := s[k]; ok {
			out[k] = v
		}
	}
	// Swagger 2.0's exclusiveMinimum/Maximum are booleans beside
	// minimum/maximum; OpenAPI 3.1 writes the bound itself.
	for _, pair := range [][2]string{{"exclusiveMinimum", "minimum"}, {"exclusiveMaximum", "maximum"}} {
		if v, ok := out[pair[0]].(bool); ok {
			if v {
				out[pair[0]] = out[pair[1]]
				delete(out, pair[1])
			} else {
				delete(out, pair[0])
			}
		}
	}
	if t, ok := s["type"]; ok {
		out["type"] = t
	}
	if t, _ := s["type"].(string); t == "file" {
		out["type"], out["contentMediaType"] = "string", "application/octet-stream"
	}
	if v, ok := s["example"]; ok {
		out["examples"] = []any{v}
	}
	if props := obj(s["properties"]); props != nil {
		conv := map[string]any{}
		for _, k := range sortedKeys(props) {
			conv[k] = u.schema(ptr+"/properties/"+esc(k), props[k])
		}
		out["properties"] = conv
		if out["type"] == nil {
			out["type"] = "object"
		}
	}
	if items, ok := s["items"]; ok {
		out["items"] = u.schema(ptr+"/items", items)
	}
	switch ap := s["additionalProperties"].(type) {
	case map[string]any:
		out["additionalProperties"] = u.schema(ptr+"/additionalProperties", ap)
		if out["type"] == nil {
			out["type"] = "object"
		}
	case bool:
		if ap && out["properties"] == nil {
			out["additionalProperties"] = map[string]any{}
			if out["type"] == nil {
				out["type"] = "object"
			}
		}
	}
	fixFormat(out)
	if s["x-nullable"] == true {
		nullType(out)
	}
	return out
}

// allOf merges the members of an allOf into one object schema: their
// properties and required lists, with references resolved. A single member
// with only a description beside it is that member.
func (u *upgrader) allOf(ptr string, s map[string]any, members []any) map[string]any {
	if len(members) == 1 && len(obj(s["properties"])) == 0 {
		out := u.schema(ptr+"/allOf/0", members[0])
		if d, ok := s["description"]; ok && out["$ref"] == nil {
			out["description"] = d
		}
		return out
	}
	merged := map[string]any{"type": "object"}
	props := map[string]any{}
	var required []any
	addFrom := func(mptr string, m map[string]any) {
		for _, k := range sortedKeys(obj(m["properties"])) {
			if _, dup := props[k]; dup {
				u.bad(mptr+"/properties/"+esc(k), "property %s is defined by two allOf members", k)
			}
			props[k] = obj(m["properties"])[k]
		}
		for _, r := range arr(m["required"]) {
			if !slices.Contains(required, r) {
				required = append(required, r)
			}
		}
	}
	for i, raw := range members {
		mptr := fmt.Sprintf("%s/allOf/%d", ptr, i)
		m := u.schema(mptr, raw)
		for range 16 {
			ref, ok := m["$ref"].(string)
			if !ok {
				break
			}
			name := strings.TrimPrefix(ref, "#/components/schemas/")
			m = u.schema("#/definitions/"+esc(name), obj(u.doc["definitions"])[name])
		}
		if t, ok := m["type"]; ok && t != "object" {
			u.bad(mptr, "an allOf member must be an object, got type %v", t)
		}
		addFrom(mptr, m)
	}
	own := u.schema(ptr, withoutAllOf(s))
	addFrom(ptr, own)
	merged["properties"] = props
	if len(required) > 0 {
		merged["required"] = required
	}
	for _, k := range []string{"description", "title"} {
		if v, ok := s[k]; ok {
			merged[k] = v
		}
	}
	return merged
}

func withoutAllOf(s map[string]any) map[string]any {
	c := map[string]any{}
	for k, v := range s {
		if k != "allOf" {
			c[k] = v
		}
	}
	return c
}

// orderedProps keeps form fields in parameter order.
func orderedProps(order []string, m map[string]any) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range order {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := marshal(k)
		vb, _ := marshal(m[k])
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return b.Bytes()
}
