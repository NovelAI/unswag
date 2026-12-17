package oas

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/novelai/unswag/internal/jsontree"
)

// FromTree builds a Document from a parsed tree, without parsing the JSON
// again. A field of the wrong JSON type is an error naming its JSON
// pointer; a field set to null is absent, as encoding/json decodes it.
// Property order is the document's.
func FromTree(t *jsontree.Tree) (*Document, error) {
	b := &treeBuilder{t: t}
	r := t.Root
	d := &Document{
		OpenAPI:      b.str("#", r, "openapi"),
		Info:         b.info("#/info", b.obj("#", r, "info")),
		ExternalDocs: b.externalDocs("#/externalDocs", b.obj("#", r, "externalDocs")),
		Security:     b.security("#/security", r["security"]),
	}
	for i, s := range b.arr("#", r, "servers") {
		p := fmt.Sprintf("#/servers/%d", i)
		d.Servers = append(d.Servers, Server{URL: b.str(p, b.objAt(p, s), "url")})
	}
	for i, x := range b.arr("#", r, "tags") {
		p := fmt.Sprintf("#/tags/%d", i)
		m := b.objAt(p, x)
		d.Tags = append(d.Tags, Tag{Name: b.str(p, m, "name"), Description: b.str(p, m, "description"), ExternalDocs: b.externalDocs(p+"/externalDocs", b.obj(p, m, "externalDocs"))})
	}
	d.Paths = Paths{}
	for p, raw := range b.obj("#", r, "paths") {
		pp := "#/paths/" + esc(p)
		item := b.objAt(pp, raw)
		pi := &PathItem{}
		for _, m := range Methods {
			if op := b.obj(pp, item, m); op != nil {
				*pi.Op(m) = b.operation(pp+"/"+m, op)
			}
		}
		d.Paths[p] = pi
	}
	if c := b.obj("#", r, "components"); c != nil {
		d.Components = &Components{}
		if s := b.obj("#/components", c, "schemas"); s != nil {
			d.Components.Schemas = map[string]*Schema{}
			for name, raw := range s {
				d.Components.Schemas[name] = b.schema("#/components/schemas/"+esc(name), raw)
			}
		}
		if s := b.obj("#/components", c, "securitySchemes"); s != nil {
			d.Components.SecuritySchemes = map[string]*SecurityScheme{}
			for name, raw := range s {
				p := "#/components/securitySchemes/" + esc(name)
				m := b.objAt(p, raw)
				d.Components.SecuritySchemes[name] = &SecurityScheme{
					Type: b.str(p, m, "type"), Description: b.str(p, m, "description"), Name: b.str(p, m, "name"),
					In: b.str(p, m, "in"), Scheme: b.str(p, m, "scheme"),
				}
			}
		}
	}
	if len(b.errs) > 0 {
		return nil, errors.Join(b.errs...)
	}
	return d, nil
}

type treeBuilder struct {
	t    *jsontree.Tree
	errs []error
}

func (b *treeBuilder) bad(ptr, k, want string, v any) {
	b.errs = append(b.errs, fmt.Errorf("%s/%s: want %s, got %s", ptr, esc(k), want, jsonType(v)))
}

func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "an object"
	case []any:
		return "an array"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case json.Number:
		return "a number"
	}
	return fmt.Sprintf("%T", v)
}

// objAt returns x as an object, reporting another type at ptr.
func (b *treeBuilder) objAt(ptr string, x any) map[string]any {
	m, ok := x.(map[string]any)
	if !ok {
		b.errs = append(b.errs, fmt.Errorf("%s: want an object, got %s", ptr, jsonType(x)))
	}
	return m
}

func (b *treeBuilder) obj(ptr string, m map[string]any, k string) map[string]any {
	v, ok := m[k]
	if !ok || v == nil {
		return nil
	}
	o, ok := v.(map[string]any)
	if !ok {
		b.bad(ptr, k, "an object", v)
	}
	return o
}

func (b *treeBuilder) arr(ptr string, m map[string]any, k string) []any {
	v, ok := m[k]
	if !ok || v == nil {
		return nil
	}
	a, ok := v.([]any)
	if !ok {
		b.bad(ptr, k, "an array", v)
	}
	return a
}

func (b *treeBuilder) str(ptr string, m map[string]any, k string) string {
	v, ok := m[k]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		b.bad(ptr, k, "a string", v)
	}
	return s
}

func (b *treeBuilder) boolean(ptr string, m map[string]any, k string) bool {
	v, ok := m[k]
	if !ok || v == nil {
		return false
	}
	x, ok := v.(bool)
	if !ok {
		b.bad(ptr, k, "a boolean", v)
	}
	return x
}

func (b *treeBuilder) optBool(ptr string, m map[string]any, k string) *bool {
	if v, ok := m[k]; !ok || v == nil {
		return nil
	}
	x := b.boolean(ptr, m, k)
	return &x
}

func (b *treeBuilder) strs(ptr string, m map[string]any, k string) []string {
	var out []string
	for i, v := range b.arr(ptr, m, k) {
		s, ok := v.(string)
		if !ok {
			b.bad(fmt.Sprintf("%s/%s", ptr, esc(k)), fmt.Sprint(i), "a string", v)
			continue
		}
		out = append(out, s)
	}
	return out
}

func (b *treeBuilder) float(ptr string, m map[string]any, k string) *float64 {
	v, ok := m[k]
	if !ok || v == nil {
		return nil
	}
	n, ok := v.(json.Number)
	if !ok {
		b.bad(ptr, k, "a number", v)
		return nil
	}
	f, err := n.Float64()
	if err != nil {
		b.bad(ptr, k, "a number", v)
		return nil
	}
	return &f
}

func (b *treeBuilder) integer(ptr string, m map[string]any, k string) *int {
	v, ok := m[k]
	if !ok || v == nil {
		return nil
	}
	n, ok := v.(json.Number)
	if !ok {
		b.bad(ptr, k, "an integer", v)
		return nil
	}
	i, err := n.Int64()
	if err != nil {
		b.bad(ptr, k, "an integer", v)
		return nil
	}
	x := int(i)
	return &x
}

func (b *treeBuilder) info(ptr string, m map[string]any) Info {
	in := Info{Title: b.str(ptr, m, "title"), Description: b.str(ptr, m, "description"), TermsOfService: b.str(ptr, m, "termsOfService"), Version: b.str(ptr, m, "version")}
	if c := b.obj(ptr, m, "contact"); c != nil {
		p := ptr + "/contact"
		in.Contact = &Contact{Name: b.str(p, c, "name"), URL: b.str(p, c, "url"), Email: b.str(p, c, "email")}
	}
	if l := b.obj(ptr, m, "license"); l != nil {
		p := ptr + "/license"
		in.License = &License{Name: b.str(p, l, "name"), URL: b.str(p, l, "url")}
	}
	return in
}

func (b *treeBuilder) externalDocs(ptr string, m map[string]any) *ExternalDocs {
	if m == nil {
		return nil
	}
	return &ExternalDocs{Description: b.str(ptr, m, "description"), URL: b.str(ptr, m, "url")}
}

// security keeps the difference between an absent list (nil) and an
// empty one.
func (b *treeBuilder) security(ptr string, x any) []map[string][]string {
	if x == nil {
		return nil
	}
	a, ok := x.([]any)
	if !ok {
		b.errs = append(b.errs, fmt.Errorf("%s: want an array, got %s", ptr, jsonType(x)))
		return nil
	}
	out := []map[string][]string{}
	for i, req := range a {
		p := fmt.Sprintf("%s/%d", ptr, i)
		m := b.objAt(p, req)
		r := map[string][]string{}
		for name := range m {
			r[name] = b.strs(p, m, name)
			if r[name] == nil {
				r[name] = []string{}
			}
		}
		out = append(out, r)
	}
	return out
}

func (b *treeBuilder) operation(ptr string, m map[string]any) *Operation {
	var security []map[string][]string
	if v, ok := m["security"]; ok {
		security = b.security(ptr+"/security", v)
	}
	o := &Operation{
		Tags: b.strs(ptr, m, "tags"), Summary: b.str(ptr, m, "summary"), Description: b.str(ptr, m, "description"),
		OperationID: b.str(ptr, m, "operationId"), Deprecated: b.boolean(ptr, m, "deprecated"), Security: security,
		Responses: map[string]*Response{}, Produces: b.strs(ptr, m, "x-unswag-produces"),
	}
	for i, raw := range b.arr(ptr, m, "parameters") {
		pp := fmt.Sprintf("%s/parameters/%d", ptr, i)
		p := b.objAt(pp, raw)
		o.Parameters = append(o.Parameters, &Parameter{
			Name: b.str(pp, p, "name"), In: b.str(pp, p, "in"), Description: b.str(pp, p, "description"),
			Required: b.boolean(pp, p, "required"), Schema: b.schemaOrNil(pp+"/schema", p["schema"]),
			Explode: b.optBool(pp, p, "explode"),
		})
	}
	if rb := b.obj(ptr, m, "requestBody"); rb != nil {
		p := ptr + "/requestBody"
		o.RequestBody = &RequestBody{Description: b.str(p, rb, "description"), Required: b.boolean(p, rb, "required"), Content: b.content(p, rb), Name: b.str(p, rb, "x-codegen-request-body-name")}
	}
	for code, raw := range b.obj(ptr, m, "responses") {
		p := ptr + "/responses/" + esc(code)
		r := b.objAt(p, raw)
		resp := &Response{Description: b.str(p, r, "description"), Failure: b.boolean(p, r, "x-unswag-failure"), Content: b.content(p, r)}
		if hs := b.obj(p, r, "headers"); hs != nil {
			resp.Headers = map[string]*Header{}
			for name, h := range hs {
				hp := p + "/headers/" + esc(name)
				hm := b.objAt(hp, h)
				resp.Headers[name] = &Header{Description: b.str(hp, hm, "description"), Schema: b.schemaOrNil(hp+"/schema", hm["schema"])}
			}
		}
		o.Responses[code] = resp
	}
	return o
}

func (b *treeBuilder) content(ptr string, parent map[string]any) map[string]*MediaType {
	c := b.obj(ptr, parent, "content")
	if c == nil {
		return nil
	}
	out := map[string]*MediaType{}
	for media, raw := range c {
		p := ptr + "/content/" + esc(media)
		m := b.objAt(p, raw)
		mt := &MediaType{Schema: b.schemaOrNil(p+"/schema", m["schema"])}
		if enc := b.obj(p, m, "encoding"); enc != nil {
			mt.Encoding = map[string]*Encoding{}
			for name, e := range enc {
				ep := p + "/encoding/" + esc(name)
				em := b.objAt(ep, e)
				mt.Encoding[name] = &Encoding{Style: b.str(ep, em, "style"), Explode: b.optBool(ep, em, "explode")}
			}
		}
		out[media] = mt
	}
	return out
}

func (b *treeBuilder) schemaOrNil(ptr string, x any) *Schema {
	if x == nil {
		return nil
	}
	return b.schema(ptr, x)
}

func (b *treeBuilder) schema(ptr string, x any) *Schema {
	m := b.objAt(ptr, x)
	s := &Schema{
		Ref: b.str(ptr, m, "$ref"), Format: b.str(ptr, m, "format"), ContentEncoding: b.str(ptr, m, "contentEncoding"),
		ContentMediaType: b.str(ptr, m, "contentMediaType"), Description: b.str(ptr, m, "description"),
		Required: b.strs(ptr, m, "required"), Enum: b.arr(ptr, m, "enum"), Default: m["default"], Examples: b.arr(ptr, m, "examples"),
		Minimum: b.float(ptr, m, "minimum"), Maximum: b.float(ptr, m, "maximum"),
		MinLength: b.integer(ptr, m, "minLength"), MaxLength: b.integer(ptr, m, "maxLength"),
		MinItems: b.integer(ptr, m, "minItems"), MaxItems: b.integer(ptr, m, "maxItems"),
		EnumVarNames: b.strs(ptr, m, "x-enum-varnames"),
	}
	switch t := m["type"].(type) {
	case nil:
	case string:
		s.Type = Types{t}
	case []any:
		s.Type = Types(b.strs(ptr, m, "type"))
	default:
		b.bad(ptr, "type", "a string or an array", t)
	}
	if props := b.obj(ptr, m, "properties"); props != nil {
		s.Properties = &Properties{}
		for _, k := range b.t.Keys(props) {
			s.Properties.Set(k, b.schema(ptr+"/properties/"+esc(k), props[k]))
		}
	}
	s.Items = b.schemaOrNil(ptr+"/items", m["items"])
	s.AdditionalProperties = b.schemaOrNil(ptr+"/additionalProperties", m["additionalProperties"])
	for i, a := range b.arr(ptr, m, "anyOf") {
		s.AnyOf = append(s.AnyOf, b.schema(fmt.Sprintf("%s/anyOf/%d", ptr, i), a))
	}
	if gs := b.obj(ptr, m, "x-unswag-goswagger"); gs != nil {
		gp := ptr + "/x-unswag-goswagger"
		s.GoSwagger = &GoSwaggerField{
			PointerRequired: b.boolean(gp, gs, "pointerRequired"), PointerOptional: b.boolean(gp, gs, "pointerOptional"),
			OmitEmpty: b.boolean(gp, gs, "omitEmpty"), Order: b.float(gp, gs, "order"),
		}
	}
	return s
}

// esc escapes a JSON pointer token.
func esc(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}
