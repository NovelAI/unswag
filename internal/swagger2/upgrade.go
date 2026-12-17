package swagger2

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/novelai/unswag/internal/jsontree"
)

// IsSwagger2 reports whether t is a Swagger 2.0 document: its "swagger"
// field is "2.0".
func IsSwagger2(t *jsontree.Tree) bool { return t.Root["swagger"] == "2.0" }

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
// than csv and multi, and references outside the document. discriminator
// is ignored.
//
// It replaces t's root with the OpenAPI 3.1 document, in place, keeping the
// document order of properties.
//
// With opts.GoSwagger it also records what the client's go-swagger
// compatibility mode needs and OpenAPI 3.1 cannot say: each operation's
// produces list (x-unswag-produces) and, on each property, how go-swagger
// renders it as a struct field (x-unswag-goswagger; see goswagger.go).
func Upgrade(t *jsontree.Tree, opts Options) error {
	u := &upgrader{doc: t.Root, t: t, goswagger: opts.GoSwagger}
	out := u.document()
	if len(u.errs) > 0 {
		return errors.Join(u.errs...)
	}
	t.Root = out
	return nil
}

// Options configures Upgrade.
type Options struct {
	// GoSwagger records go-swagger's rendering of operations and
	// properties for the client's go-swagger compatibility mode.
	GoSwagger bool
}

type upgrader struct {
	doc       map[string]any
	t         *jsontree.Tree
	errs      []error
	goswagger bool
	// defs holds converted definitions, so each is converted (and its
	// errors reported) once; converting marks one in progress to catch
	// allOf cycles.
	defs       map[string]map[string]any
	converting map[string]bool
}

// definition returns the converted definition name.
func (u *upgrader) definition(name string) map[string]any {
	if d, ok := u.defs[name]; ok {
		return d
	}
	ptr := "#/definitions/" + esc(name)
	if u.converting[name] {
		u.bad(ptr, "allOf members refer back to %s", name)
		return map[string]any{}
	}
	if u.defs == nil {
		u.defs, u.converting = map[string]map[string]any{}, map[string]bool{}
	}
	u.converting[name] = true
	d := u.schema(ptr, obj(u.doc["definitions"])[name])
	delete(u.converting, name)
	u.defs[name] = d
	return d
}

func (u *upgrader) bad(ptr, format string, args ...any) {
	u.errs = append(u.errs, fmt.Errorf("%s: %s", ptr, fmt.Sprintf(format, args...)))
}

func obj(x any) map[string]any { m, _ := x.(map[string]any); return m }

// objAt returns x as an object, reporting another JSON type at ptr; an
// absent value (nil) is not reported.
func (u *upgrader) objAt(ptr string, x any) map[string]any {
	m, ok := x.(map[string]any)
	if !ok && x != nil {
		u.bad(ptr, "must be an object")
	}
	return m
}

// arrAt is objAt for arrays.
func (u *upgrader) arrAt(ptr string, x any) []any {
	a, ok := x.([]any)
	if !ok && x != nil {
		u.bad(ptr, "must be an array")
	}
	return a
}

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
			schemas[name] = u.definition(name)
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
	docPaths := u.objAt("#/paths", u.doc["paths"])
	for _, p := range sortedKeys(docPaths) {
		if strings.HasPrefix(p, "x-") {
			continue // a vendor extension, not a path
		}
		pp := "#/paths/" + esc(p)
		item := u.objAt(pp, docPaths[p])
		if item == nil {
			continue
		}
		if _, ok := item["trace"]; ok {
			u.bad(pp+"/trace", "Swagger 2.0 has no trace operations")
		}
		if ref, ok := item["$ref"]; ok {
			u.bad(pp+"/$ref", "path item references are not supported, got %v", ref)
			continue
		}
		shared := u.arrAt(pp+"/parameters", item["parameters"])
		outItem := map[string]any{}
		for _, m := range []string{"get", "put", "post", "delete", "options", "head", "patch"} {
			if op := u.objAt(pp+"/"+m, item[m]); op != nil {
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
	p := u.objAt(ptr, raw)
	if p == nil {
		if raw == nil {
			u.bad(ptr, "must be an object")
		}
		return nil, ptr
	}
	ref, ok := p["$ref"].(string)
	if !ok {
		return p, ptr
	}
	name, local := strings.CutPrefix(ref, "#/parameters/")
	name = unescapeRef(name)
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
	if u.goswagger {
		out["x-unswag-produces"] = toAny(produces)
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
	add(ptr+"/parameters", u.arrAt(ptr+"/parameters", op["parameters"]))

	var outParams []any
	var form []entry
	for _, e := range params {
		switch e.p["in"] {
		case "body":
			if out["requestBody"] != nil {
				u.bad(e.ptr, "an operation can have only one body parameter")
				continue
			}
			body := map[string]any{"content": map[string]any{}}
			schema := u.schema(e.ptr+"/schema", e.p["schema"])
			for _, m := range u.mediaFor(schema, consumes, false) {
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
		multipart := slices.ContainsFunc(consumes, func(m string) bool { return baseMime(m) == "multipart/form-data" })
		for _, e := range form {
			name, _ := e.p["name"].(string)
			s := u.simpleSchema(e.ptr, e.p)
			files := e.p["type"] == "file" || (e.p["type"] == "array" && obj(e.p["items"])["type"] == "file")
			if files {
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
			// Files are one part each, whatever collectionFormat says
			// (swag writes csv for []file).
			if e.p["type"] == "array" && !files {
				switch cf, _ := e.p["collectionFormat"].(string); cf {
				case "", "csv":
					encoding[name] = map[string]any{"style": "form", "explode": false}
				case "multi":
				default:
					u.bad(e.ptr+"/collectionFormat", "collectionFormat %s is not supported (csv or multi)", cf)
				}
			}
		}
		u.t.SetOrder(props, order)
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		// The declared spelling, with any parameters, is what is sent.
		want := "application/x-www-form-urlencoded"
		if multipart {
			want = "multipart/form-data"
		}
		mt := want
		if i := slices.IndexFunc(consumes, func(m string) bool { return baseMime(m) == want }); i >= 0 {
			mt = consumes[i]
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
	opResponses := u.objAt(ptr+"/responses", op["responses"])
	if op["responses"] == nil {
		u.bad(ptr, "an operation needs responses")
	}
	for _, code := range sortedKeys(opResponses) {
		rp := ptr + "/responses/" + esc(code)
		if strings.HasPrefix(code, "x-") {
			continue
		}
		r := u.objAt(rp, opResponses[code])
		if r == nil {
			continue
		}
		if ref, ok := r["$ref"].(string); ok {
			name, local := strings.CutPrefix(ref, "#/responses/")
			name = unescapeRef(name)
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
		// default describes errors when the operation lists a success, as
		// go-swagger reads it.
		if code == "default" && hasSuccess(obj(op["responses"])) {
			resp["x-unswag-failure"] = true
		}
		if raw, ok := r["schema"]; ok {
			var schema map[string]any
			if obj(raw)["type"] == "file" {
				schema = map[string]any{"type": "string", "contentMediaType": "application/octet-stream"}
			} else {
				schema = u.schema(rp+"/schema", raw)
			}
			content := map[string]any{}
			failure := code[0] == '4' || code[0] == '5' || resp["x-unswag-failure"] == true
			for _, m := range u.mediaFor(schema, produces, failure) {
				content[m] = map[string]any{"schema": schema}
			}
			resp["content"] = content
		}
		if hs := u.objAt(rp+"/headers", r["headers"]); len(hs) > 0 {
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

func hasSuccess(responses map[string]any) bool {
	for code := range responses {
		if len(code) == 3 && code[0] == '2' {
			return true
		}
	}
	return false
}

// mediaFor picks the media types of declared (an operation's consumes or
// produces) that fit a schema, since Swagger 2.0 lists them per operation,
// not per body: bytes take the non-JSON types (application/octet-stream if
// none), an object or array the JSON ones, with */* read as JSON, and a
// string any type. An error object under no JSON type (a PDF or JWT
// endpoint's JSON error) is filed under application/json, which is what
// servers send for errors. References are followed to decide.
func (u *upgrader) mediaFor(schema map[string]any, declared []string, failure bool) []string {
	target := u.resolve(schema)
	binary := target["contentMediaType"] != nil && target["type"] == "string"
	var out []string
	switch {
	case binary:
		for _, m := range declared {
			if !isJSONMedia(m) && baseMime(m) != "*/*" {
				out = append(out, m)
			}
		}
		if len(out) == 0 {
			out = []string{"application/octet-stream"}
		}
	case target["type"] == "string":
		out = declared
	default:
		for _, m := range declared {
			if isJSONMedia(m) {
				out = append(out, m)
			}
		}
		if len(out) == 0 && (failure || slices.ContainsFunc(declared, func(m string) bool { return baseMime(m) == "*/*" })) {
			out = []string{"application/json"}
		}
		if len(out) == 0 {
			out = declared
		}
	}
	return out
}

// resolve follows converted references and nullable wrappers to the
// schema they name.
func (u *upgrader) resolve(s map[string]any) map[string]any {
	for range 16 {
		if x, ok := nullableMember(s); ok {
			s = x
			continue
		}
		ref, ok := s["$ref"].(string)
		if !ok {
			return s
		}
		s = u.definition(unescapeRef(strings.TrimPrefix(ref, "#/components/schemas/")))
	}
	return s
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
	for _, k := range []string{"type", "format", "default", "enum", "minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems", "pattern", "x-enum-varnames", "multipleOf", "uniqueItems"} {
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

// fixFormat turns Swagger 2.0 string formats into their OpenAPI 3.1 form,
// and gives an integer without a format the int64 width go-swagger uses.
func fixFormat(s map[string]any) {
	if s["type"] == "integer" && s["format"] == nil {
		s["format"] = "int64"
	}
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
	"required", "x-enum-varnames", "multipleOf", "uniqueItems",
}

// schema converts a Swagger 2.0 schema object.
func (u *upgrader) schema(ptr string, raw any) map[string]any {
	s := obj(raw)
	if s == nil {
		u.bad(ptr, "a schema must be an object")
		return map[string]any{}
	}
	// discriminator is ignored: the schema is generated as the object it
	// describes, without the polymorphic dispatch.
	if ref, ok := s["$ref"].(string); ok {
		name, local := strings.CutPrefix(ref, "#/definitions/")
		name = unescapeRef(name)
		if !local || obj(u.doc["definitions"])[name] == nil {
			u.bad(ptr+"/$ref", "no definition %q", ref)
			return map[string]any{}
		}
		return refTo(name, s["x-nullable"] == true, s["description"])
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
			bound, has := out[pair[1]]
			delete(out, pair[0])
			if v && has {
				out[pair[0]] = bound
				delete(out, pair[1])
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
	if props := u.objAt(ptr+"/properties", s["properties"]); props != nil {
		conv := map[string]any{}
		keys := u.t.Keys(props)
		for _, k := range keys {
			c := u.schema(ptr+"/properties/"+esc(k), props[k])
			if u.goswagger {
				c = u.withGoSwaggerField(c, props[k])
			}
			conv[k] = c
		}
		u.t.SetOrder(conv, keys)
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
	// A single member with only documentation beside it is that member:
	// swag writes a described or nullable reference this way.
	if len(members) == 1 && onlyDocs(s) {
		m := obj(members[0])
		if ref, ok := m["$ref"].(string); ok {
			name, local := strings.CutPrefix(ref, "#/definitions/")
			name = unescapeRef(name)
			if !local || obj(u.doc["definitions"])[name] == nil {
				u.bad(ptr+"/allOf/0/$ref", "no definition %q", ref)
				return map[string]any{}
			}
			out := refTo(name, s["x-nullable"] == true || m["x-nullable"] == true, s["description"])
			// Value keywords beside the reference (a narrowed enum, a
			// default) stay beside it; OpenAPI 3.1 allows them there.
			for _, k := range []string{"default", "enum", "format", "minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems", "pattern", "x-enum-varnames"} {
				if v, ok := s[k]; ok {
					out[k] = v
				}
			}
			if v, ok := s["example"]; ok {
				out["examples"] = []any{v}
			}
			return out
		}
	}
	merged := map[string]any{"type": "object"}
	props := map[string]any{}
	var order []string
	var required []any
	// A later member's property replaces an earlier one of the same name:
	// swag writes Response{data=X} as allOf [Response, {data: X}].
	addFrom := func(m map[string]any) {
		for _, k := range u.t.Keys(obj(m["properties"])) {
			if _, dup := props[k]; !dup {
				order = append(order, k)
			}
			props[k] = obj(m["properties"])[k]
		}
		for _, r := range arr(m["required"]) {
			name, ok := r.(string)
			if !ok {
				u.bad(ptr+"/allOf", "a required entry must be a string, got %v", r)
				continue
			}
			if !slices.Contains(required, any(name)) {
				required = append(required, name)
			}
		}
	}
	for i, raw := range members {
		mptr := fmt.Sprintf("%s/allOf/%d", ptr, i)
		m := u.schema(mptr, raw)
		for range 16 {
			if x, ok := nullableMember(m); ok {
				m = x
				continue
			}
			ref, ok := m["$ref"].(string)
			if !ok {
				break
			}
			m = u.definition(unescapeRef(strings.TrimPrefix(ref, "#/components/schemas/")))
		}
		if t, ok := m["type"]; ok && t != "object" && !slices.Equal(arr(t), []any{"object", "null"}) {
			u.bad(mptr, "an allOf member must be an object, got type %v", t)
		}
		if m["additionalProperties"] != nil && m["properties"] == nil {
			u.bad(mptr, "an allOf member that is a map cannot be merged into an object")
		}
		addFrom(m)
	}
	if s["additionalProperties"] != nil {
		u.bad(ptr+"/additionalProperties", "additionalProperties beside allOf is not supported")
	}
	addFrom(u.schema(ptr, withoutAllOf(s)))
	u.t.SetOrder(props, order)
	merged["properties"] = props
	if len(required) > 0 {
		merged["required"] = required
	}
	for _, k := range []string{"description", "title"} {
		if v, ok := s[k]; ok {
			merged[k] = v
		}
	}
	if s["x-nullable"] == true {
		nullType(merged)
	}
	return merged
}

// refTo is a reference to definition name, nullable or with a description.
// OpenAPI 3.1 keeps a description beside $ref.
func refTo(name string, nullable bool, description any) map[string]any {
	out := map[string]any{"$ref": "#/components/schemas/" + esc(name)}
	if nullable {
		out = map[string]any{"anyOf": []any{out, map[string]any{"type": "null"}}}
	}
	if description != nil {
		out["description"] = description
	}
	return out
}

// onlyDocs reports whether s has nothing beside allOf but documentation,
// nullability and value keywords that apply to the single member.
func onlyDocs(s map[string]any) bool {
	for k := range s {
		switch k {
		case "allOf", "description", "title", "x-nullable", "readOnly", "example",
			"default", "enum", "format", "minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems", "pattern":
		default:
			if !strings.HasPrefix(k, "x-") {
				return false
			}
		}
	}
	return true
}

// nullableMember returns X for a converted anyOf [X, {type: null}].
func nullableMember(m map[string]any) (map[string]any, bool) {
	alts := arr(m["anyOf"])
	if len(alts) != 2 {
		return nil, false
	}
	for i, a := range alts {
		if t, ok := obj(a)["type"]; ok && t == "null" {
			return obj(alts[1-i]), true
		}
	}
	return nil, false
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
