// Package swagger2 writes the Swagger 2.0 form of an OpenAPI 3.1 document
// that slopapi gen built, for tools that read only Swagger 2.0, such as
// go-swagger.
//
// The output follows swag where swag's choices are what such tools expect:
// a body parameter keeps its @Param name, an operation has an operationId
// only when @ID sets one, a pointer to a component is a $ref, and a
// component reference with a description is wrapped in allOf.
//
// A response whose media types have different schemas (content
// negotiation) keeps the JSON schema, since a Swagger 2.0 response has one.
//
// Constructs that Swagger 2.0 cannot express are errors, each naming the
// JSON pointer of the construct in the OpenAPI 3.1 document: cookie
// parameters, cookie API keys, query map parameters, arrays of files,
// responses with different schemas none of which is JSON, and trace
// operations.
package swagger2

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/novelai/slopapi/internal/oas"
)

type document struct {
	Swagger             string                           `json:"swagger"`
	Info                oas.Info                         `json:"info"`
	Host                string                           `json:"host,omitempty"`
	BasePath            string                           `json:"basePath,omitempty"`
	Schemes             []string                         `json:"schemes,omitempty"`
	Paths               map[string]map[string]*operation `json:"paths"`
	Definitions         map[string]*schema               `json:"definitions,omitempty"`
	SecurityDefinitions map[string]*securityScheme       `json:"securityDefinitions,omitempty"`
	Security            []map[string][]string            `json:"security,omitempty"`
	Tags                []oas.Tag                        `json:"tags,omitempty"`
	ExternalDocs        *oas.ExternalDocs                `json:"externalDocs,omitempty"`
}

type operation struct {
	Tags        []string              `json:"tags,omitempty"`
	Summary     string                `json:"summary,omitempty"`
	Description string                `json:"description,omitempty"`
	OperationID string                `json:"operationId,omitempty"`
	Consumes    []string              `json:"consumes,omitempty"`
	Produces    []string              `json:"produces,omitempty"`
	Parameters  []*parameter          `json:"parameters,omitempty"`
	Responses   map[string]*response  `json:"responses"`
	Deprecated  bool                  `json:"deprecated,omitempty"`
	Security    []map[string][]string `json:"security,omitzero"`
}

// simple holds the fields of a non-body parameter, a header and an items
// object, which Swagger 2.0 describes without a schema.
type simple struct {
	Type             string   `json:"type,omitempty"`
	Format           string   `json:"format,omitempty"`
	Items            *simple  `json:"items,omitempty"`
	CollectionFormat string   `json:"collectionFormat,omitempty"`
	Default          any      `json:"default,omitempty"`
	Maximum          *float64 `json:"maximum,omitempty"`
	Minimum          *float64 `json:"minimum,omitempty"`
	MaxLength        *int     `json:"maxLength,omitempty"`
	MinLength        *int     `json:"minLength,omitempty"`
	MaxItems         *int     `json:"maxItems,omitempty"`
	MinItems         *int     `json:"minItems,omitempty"`
	Enum             []any    `json:"enum,omitempty"`
	EnumVarNames     []string `json:"x-enum-varnames,omitempty"`
	Example          any      `json:"x-example,omitempty"`
	// Values holds an enum that go-swagger cannot name (see setEnum).
	Values []any `json:"x-slopapi-enum,omitempty"`
}

type parameter struct {
	Name        string  `json:"name"`
	In          string  `json:"in"`
	Description string  `json:"description,omitempty"`
	Required    bool    `json:"required,omitempty"`
	Schema      *schema `json:"schema,omitempty"`
	simple
}

type header struct {
	Description string `json:"description,omitempty"`
	simple
}

type response struct {
	Description string             `json:"description"`
	Schema      *schema            `json:"schema,omitempty"`
	Headers     map[string]*header `json:"headers,omitempty"`
	Failure     bool               `json:"x-slopapi-failure,omitempty"`
}

type schema struct {
	Ref                  string      `json:"$ref,omitempty"`
	AllOf                []*schema   `json:"allOf,omitempty"`
	Type                 string      `json:"type,omitempty"`
	Format               string      `json:"format,omitempty"`
	Description          string      `json:"description,omitempty"`
	Properties           *properties `json:"properties,omitempty"`
	Required             []string    `json:"required,omitempty"`
	Items                *schema     `json:"items,omitempty"`
	AdditionalProperties *schema     `json:"additionalProperties,omitempty"`
	Enum                 []any       `json:"enum,omitempty"`
	Default              any         `json:"default,omitempty"`
	Example              any         `json:"example,omitempty"`
	Maximum              *float64    `json:"maximum,omitempty"`
	Minimum              *float64    `json:"minimum,omitempty"`
	MaxLength            *int        `json:"maxLength,omitempty"`
	MinLength            *int        `json:"minLength,omitempty"`
	MaxItems             *int        `json:"maxItems,omitempty"`
	MinItems             *int        `json:"minItems,omitempty"`
	Nullable             bool        `json:"x-nullable,omitempty"`
	EnumVarNames         []string    `json:"x-enum-varnames,omitempty"`
	Values               []any       `json:"x-slopapi-enum,omitempty"`
}

// properties keeps the order of the OpenAPI 3.1 document.
type properties struct {
	keys []string
	m    map[string]*schema
}

func (p *properties) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range p.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, err := marshal(k)
		if err != nil {
			return nil, err
		}
		vb, err := marshal(p.m[k])
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

type securityScheme struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Name        string `json:"name,omitempty"`
	In          string `json:"in,omitempty"`
}

type converter struct {
	doc  *oas.Document
	errs []error
}

func (c *converter) bad(ptr, format string, args ...any) {
	c.errs = append(c.errs, fmt.Errorf("%s: %s", ptr, fmt.Sprintf(format, args...)))
}

// Convert returns the Swagger 2.0 document for doc, serialized like
// oas.Encode: 2-space indented JSON with a trailing newline and no HTML
// escaping. The error lists every construct that Swagger 2.0 cannot
// express.
func Convert(doc *oas.Document) ([]byte, error) {
	c := &converter{doc: doc}
	out := &document{
		Swagger:      "2.0",
		Info:         doc.Info,
		Paths:        map[string]map[string]*operation{},
		Tags:         doc.Tags,
		ExternalDocs: doc.ExternalDocs,
		Security:     doc.Security,
	}
	c.servers(out)
	if doc.Components != nil {
		if len(doc.Components.Schemas) > 0 {
			out.Definitions = map[string]*schema{}
		}
		for _, name := range oas.SortedKeys(doc.Components.Schemas) {
			out.Definitions[name] = c.schema("#/components/schemas/"+esc(name), doc.Components.Schemas[name])
		}
		for _, name := range oas.SortedKeys(doc.Components.SecuritySchemes) {
			if s := c.securityScheme("#/components/securitySchemes/"+esc(name), doc.Components.SecuritySchemes[name]); s != nil {
				if out.SecurityDefinitions == nil {
					out.SecurityDefinitions = map[string]*securityScheme{}
				}
				out.SecurityDefinitions[name] = s
			}
		}
	}
	for _, p := range oas.SortedKeys(doc.Paths) {
		item := doc.Paths[p]
		for _, m := range oas.Methods {
			op := *item.Op(m)
			if op == nil {
				continue
			}
			ptr := "#/paths/" + esc(p) + "/" + m
			if m == "trace" {
				c.bad(ptr, "Swagger 2.0 has no trace operations")
				continue
			}
			if out.Paths[p] == nil {
				out.Paths[p] = map[string]*operation{}
			}
			out.Paths[p][m] = c.operation(ptr, op)
		}
	}
	if len(c.errs) > 0 {
		return nil, errors.Join(c.errs...)
	}
	raw, err := marshal(out)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return nil, err
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}

// servers sets host, basePath and schemes. slopapi writes one server per
// scheme for the same host and base path, or a single base path.
func (c *converter) servers(out *document) {
	for i, s := range c.doc.Servers {
		u, err := url.Parse(s.URL)
		if err != nil {
			c.bad(fmt.Sprintf("#/servers/%d", i), "bad URL: %v", err)
			continue
		}
		host, base := u.Host, u.Path
		if i > 0 && (host != out.Host || base != out.BasePath) {
			c.bad(fmt.Sprintf("#/servers/%d", i), "servers with different hosts or paths cannot be written in Swagger 2.0")
			continue
		}
		out.Host, out.BasePath = host, base
		if u.Scheme != "" && !slices.Contains(out.Schemes, u.Scheme) {
			out.Schemes = append(out.Schemes, u.Scheme)
		}
	}
}

func (c *converter) securityScheme(ptr string, s *oas.SecurityScheme) *securityScheme {
	switch {
	case s.Type == "apiKey" && (s.In == "header" || s.In == "query"):
		return &securityScheme{Type: "apiKey", Description: s.Description, Name: s.Name, In: s.In}
	case s.Type == "http" && s.Scheme == "basic":
		return &securityScheme{Type: "basic", Description: s.Description}
	case s.Type == "http" && s.Scheme == "bearer":
		// Swagger 2.0 has no bearer scheme; swag writes it as an API key in
		// the Authorization header, whose value includes "Bearer ".
		return &securityScheme{Type: "apiKey", Description: s.Description, Name: "Authorization", In: "header"}
	case s.Type == "apiKey":
		c.bad(ptr, "an API key in a %s cannot be written in Swagger 2.0", s.In)
	default:
		c.bad(ptr, "security scheme type %q cannot be written in Swagger 2.0", s.Type)
	}
	return nil
}

func (c *converter) operation(ptr string, op *oas.Operation) *operation {
	o := &operation{
		Tags:        op.Tags,
		Summary:     op.Summary,
		Description: op.Description,
		Deprecated:  op.Deprecated,
		Security:    op.Security,
		Responses:   map[string]*response{},
	}
	if !op.DefaultID {
		o.OperationID = op.OperationID
	}
	for i, p := range op.Parameters {
		if q := c.parameter(fmt.Sprintf("%s/parameters/%d", ptr, i), p); q != nil {
			o.Parameters = append(o.Parameters, q)
		}
	}
	if rb := op.RequestBody; rb != nil {
		o.Consumes = oas.SortedKeys(rb.Content)
		o.Parameters = append(o.Parameters, c.body(ptr+"/requestBody", rb)...)
	}
	for _, code := range oas.SortedKeys(op.Responses) {
		r := op.Responses[code]
		rp := ptr + "/responses/" + esc(code)
		out := &response{Description: r.Description, Failure: r.Failure}
		// A Swagger 2.0 response has one schema. When the media types
		// differ (content negotiation: a file or JSON), the JSON one is
		// written; produces still lists every type.
		var first []byte
		differ, jsonSchema := false, (*schema)(nil)
		for _, m := range oas.SortedKeys(r.Content) {
			if !slices.Contains(o.Produces, m) {
				o.Produces = append(o.Produces, m)
			}
			s := c.responseSchema(rp+"/content/"+esc(m)+"/schema", r.Content[m].Schema)
			if jsonSchema == nil && isJSONMedia(m) {
				jsonSchema = s
			}
			b, _ := marshal(s)
			switch {
			case first == nil:
				first, out.Schema = b, s
			case !bytes.Equal(first, b):
				differ = true
			}
		}
		if differ {
			if jsonSchema == nil {
				c.bad(rp+"/content", "the media types have different schemas and none is JSON; a Swagger 2.0 response has one schema")
			}
			out.Schema = jsonSchema
		}
		for _, name := range oas.SortedKeys(r.Headers) {
			h := r.Headers[name]
			sm := c.simple(rp+"/headers/"+esc(name)+"/schema", h.Schema, false)
			if sm == nil {
				continue
			}
			if out.Headers == nil {
				out.Headers = map[string]*header{}
			}
			out.Headers[name] = &header{Description: withEnumNote(h.Description, sm), simple: *sm}
		}
		o.Responses[code] = out
	}
	slices.Sort(o.Produces)
	return o
}

func (c *converter) parameter(ptr string, p *oas.Parameter) *parameter {
	switch p.In {
	case "path", "query", "header":
	default:
		c.bad(ptr, "%s parameters cannot be written in Swagger 2.0", p.In)
		return nil
	}
	sm := c.simple(ptr+"/schema", p.Schema, false)
	if sm == nil {
		return nil
	}
	if sm.Type == "array" {
		switch {
		case p.In == "query" && (p.Explode == nil || *p.Explode):
			sm.CollectionFormat = "multi"
		default:
			sm.CollectionFormat = "csv" // query with explode false; path and header (simple style)
		}
	}
	return &parameter{Name: p.Name, In: p.In, Description: withEnumNote(p.Description, sm), Required: p.Required, simple: *sm}
}

// body returns the body parameter, or the formData parameters of a form
// body. A body that offers JSON is a body parameter even when it also
// offers a form, as clients send JSON then.
func (c *converter) body(ptr string, rb *oas.RequestBody) []*parameter {
	jsonMedia, formMedia := "", ""
	for _, m := range oas.SortedKeys(rb.Content) {
		switch {
		case isJSONMedia(m):
			if jsonMedia == "" {
				jsonMedia = m
			}
		case isFormMedia(m):
			formMedia = m
		}
	}
	name := rb.Name
	if name == "" {
		name = "body"
	}
	if jsonMedia == "" && formMedia != "" {
		return c.formParams(ptr+"/content/"+esc(formMedia), rb.Content[formMedia])
	}
	m := jsonMedia
	if m == "" {
		m = oas.SortedKeys(rb.Content)[0]
	}
	s := c.schema(ptr+"/content/"+esc(m)+"/schema", rb.Content[m].Schema)
	return []*parameter{{Name: name, In: "body", Description: rb.Description, Required: rb.Required, Schema: s}}
}

func (c *converter) formParams(ptr string, mt *oas.MediaType) []*parameter {
	obj := c.deref(mt.Schema)
	if obj == nil || obj.Properties.Len() == 0 {
		c.bad(ptr+"/schema", "a form body must be an object with properties")
		return nil
	}
	var out []*parameter
	for _, k := range obj.Properties.Keys {
		pp := ptr + "/schema/properties/" + esc(k)
		ps := obj.Properties.Map[k]
		sm := c.simple(pp, ps, true)
		if sm == nil {
			continue
		}
		if sm.Type == "array" {
			if e := mt.Encoding[k]; e != nil && e.Explode != nil && !*e.Explode {
				sm.CollectionFormat = "csv"
			} else {
				sm.CollectionFormat = "multi"
			}
		}
		out = append(out, &parameter{Name: k, In: "formData", Description: withEnumNote(ps.Description, sm), Required: slices.Contains(obj.Required, k), simple: *sm})
	}
	return out
}

// simple converts the schema of a non-body parameter, form field or
// header: a scalar or an array of scalars, with components inlined. form
// allows a file (type: file).
func (c *converter) simple(ptr string, s *oas.Schema, form bool) *simple {
	use := s // the schema at the use site, which may add keywords to a reference
	s = c.deref(s)
	if s == nil {
		c.bad(ptr, "missing schema")
		return nil
	}
	out := &simple{
		Default: s.Default, Maximum: s.Maximum, Minimum: s.Minimum,
		MaxLength: s.MaxLength, MinLength: s.MinLength, MaxItems: s.MaxItems, MinItems: s.MinItems,
	}
	if len(s.Examples) > 0 {
		out.Example = s.Examples[0]
	}
	out.Enum, out.EnumVarNames, out.Values = setEnum(s)
	// A default, narrowed enum, example or bound written beside a
	// reference (@Param mode query Mode false "" default(a)) belongs to
	// this parameter and replaces the component's.
	if use != s && use != nil {
		if use.Default != nil {
			out.Default = use.Default
		}
		if len(use.Examples) > 0 {
			out.Example = use.Examples[0]
		}
		if len(use.Enum) > 0 {
			out.Enum, out.EnumVarNames, out.Values = setEnum(use)
		}
		for _, b := range []struct{ dst, src **float64 }{{&out.Minimum, &use.Minimum}, {&out.Maximum, &use.Maximum}} {
			if *b.src != nil {
				*b.dst = *b.src
			}
		}
		for _, b := range []struct{ dst, src **int }{{&out.MinLength, &use.MinLength}, {&out.MaxLength, &use.MaxLength}, {&out.MinItems, &use.MinItems}, {&out.MaxItems, &use.MaxItems}} {
			if *b.src != nil {
				*b.dst = *b.src
			}
		}
	}
	switch t := s.Type.NonNull(); t {
	case "string":
		out.Type, out.Format = "string", s.Format
		switch {
		case s.ContentMediaType != "" && s.ContentEncoding == "" && form:
			out.Type, out.Format = "file", ""
		case s.ContentEncoding == "base64":
			out.Format = "byte"
		case s.ContentMediaType != "":
			out.Format = "binary"
		}
	case "integer", "number", "boolean":
		out.Type, out.Format = t, s.Format
	case "array":
		items := c.simple(ptr+"/items", s.Items, false)
		if items == nil {
			return nil
		}
		if items.Type == "array" {
			c.bad(ptr, "an array of arrays cannot be a Swagger 2.0 parameter")
			return nil
		}
		if form && c.deref(s.Items) != nil && c.deref(s.Items).ContentMediaType != "" && c.deref(s.Items).ContentEncoding == "" {
			c.bad(ptr, "an array of files cannot be written in Swagger 2.0")
			return nil
		}
		out.Type, out.Items = "array", items
	case "object":
		c.bad(ptr, "an object (a map or struct) cannot be a Swagger 2.0 parameter")
		return nil
	default:
		c.bad(ptr, "a parameter without a type cannot be written in Swagger 2.0")
		return nil
	}
	return out
}

// deref follows a reference, and a nullable anyOf, to the schema it names.
func (c *converter) deref(s *oas.Schema) *oas.Schema {
	for range 16 {
		if s == nil {
			return nil
		}
		if s.Ref != "" {
			if c.doc.Components == nil {
				return nil
			}
			s = c.doc.Components.Schemas[s.RefName()]
			continue
		}
		if x, ok := nullable(s); ok {
			s = x
			continue
		}
		return s
	}
	return nil
}

// nullable returns X for anyOf [X, {type: null}].
func nullable(s *oas.Schema) (*oas.Schema, bool) {
	if len(s.AnyOf) != 2 {
		return nil, false
	}
	for i, a := range s.AnyOf {
		if len(a.Type) == 1 && a.Type[0] == "null" {
			return s.AnyOf[1-i], true
		}
	}
	return nil, false
}

// responseSchema is schema, except that a binary body is type: file, as
// Swagger 2.0 writes a file response.
func (c *converter) responseSchema(ptr string, s *oas.Schema) *schema {
	if s != nil && s.Ref == "" && s.Type.NonNull() == "string" && s.ContentMediaType != "" && s.ContentEncoding == "" {
		return &schema{Type: "file", Description: s.Description}
	}
	return c.schema(ptr, s)
}

func (c *converter) schema(ptr string, s *oas.Schema) *schema {
	if s == nil {
		return nil
	}
	if len(s.AnyOf) > 0 {
		x, ok := nullable(s)
		if !ok {
			c.bad(ptr+"/anyOf", "only anyOf [X, {type: null}] can be written in Swagger 2.0")
			return nil
		}
		inner := c.schema(ptr+"/anyOf", x)
		if inner == nil {
			return nil
		}
		if inner.Ref == "" && inner.AllOf == nil {
			inner.Nullable = true
			c.siblings(inner, s)
			return inner
		}
		// A nullable reference: x-nullable beside the $ref, which go-swagger
		// and the client reader honour, or, with other keywords to keep
		// (a description, default, narrowed enum), on an allOf wrapper,
		// since Swagger 2.0 ignores keywords beside $ref.
		wrapper := inner
		if inner.Ref != "" {
			wrapper = &schema{AllOf: []*schema{inner}}
		}
		c.siblings(wrapper, s)
		wrapper.Nullable = true
		if inner.Ref != "" && wrapper.Description == "" && wrapper.Default == nil && wrapper.Example == nil && wrapper.Enum == nil && wrapper.Values == nil && wrapper.Format == "" && !hasBounds(wrapper) {
			return &schema{Ref: inner.Ref, Nullable: true}
		}
		return wrapper
	}
	out := &schema{
		Format: s.Format, Description: s.Description, Required: s.Required,
		Default: s.Default, Maximum: s.Maximum, Minimum: s.Minimum,
		MaxLength: s.MaxLength, MinLength: s.MinLength, MaxItems: s.MaxItems, MinItems: s.MinItems,
	}
	out.Enum, out.EnumVarNames, out.Values = setEnum(s)
	if out.Values != nil {
		out.Description = enumNote(out.Description, out.Values)
	}
	if len(s.Examples) > 0 {
		out.Example = s.Examples[0]
	}
	if s.Ref != "" {
		ref := &schema{Ref: "#/definitions/" + s.RefName()}
		// Keywords beside a $ref are ignored in Swagger 2.0; swag wraps the
		// reference in allOf to keep a description. An enum beside it (a
		// validate:"oneof" narrowing a named enum) stays on the wrapper.
		if out.Description == "" && out.Default == nil && out.Example == nil && out.Enum == nil && out.Values == nil && out.Format == "" && !hasBounds(out) {
			return ref
		}
		out.AllOf = []*schema{ref}
		return out
	}
	var types []string
	for _, t := range s.Type {
		if t == "null" {
			out.Nullable = true
		} else {
			types = append(types, t)
		}
	}
	if len(types) > 1 {
		c.bad(ptr+"/type", "a schema of several types cannot be written in Swagger 2.0")
		return nil
	}
	if len(types) == 1 {
		out.Type = types[0]
	}
	switch {
	case out.Type == "string" && s.ContentEncoding == "base64":
		out.Format = "byte"
	case out.Type == "string" && s.ContentMediaType != "":
		out.Format = "binary"
	}
	if s.Properties.Len() > 0 {
		out.Properties = &properties{m: map[string]*schema{}}
		for _, k := range s.Properties.Keys {
			out.Properties.keys = append(out.Properties.keys, k)
			out.Properties.m[k] = c.schema(ptr+"/properties/"+esc(k), s.Properties.Map[k])
		}
	}
	if s.Items != nil {
		out.Items = c.schema(ptr+"/items", s.Items)
	}
	if s.AdditionalProperties != nil {
		out.AdditionalProperties = c.schema(ptr+"/additionalProperties", s.AdditionalProperties)
	}
	return out
}

// setEnum returns the enum and its variable names for the Swagger 2.0
// document, or, when go-swagger could not name the constants, the values to
// write as x-slopapi-enum instead. go-swagger names an enum constant after
// the value's letters and digits, so values that differ only in other
// characters ("<" and ">") give constants of the same name, which do not
// compile.
func setEnum(s *oas.Schema) (enum []any, names []string, values []any) {
	enum, names = dropNull(s.Enum, s.EnumVarNames)
	seen := map[string]bool{}
	for _, v := range enum {
		str, ok := v.(string)
		if !ok {
			continue
		}
		key := strings.ToLower(strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, str))
		// A value without letters or digits gives a constant named like
		// the type itself, which collides with it even when alone.
		if key == "" || seen[key] {
			return nil, nil, enum
		}
		seen[key] = true
	}
	return enum, names, nil
}

// withEnumNote is enumNote for a parameter or header whose enum (or whose
// items' enum) is written as x-slopapi-enum.
func withEnumNote(desc string, sm *simple) string {
	switch {
	case sm.Values != nil:
		return enumNote(desc, sm.Values)
	case sm.Items != nil && sm.Items.Values != nil:
		return enumNote(desc, sm.Items.Values)
	}
	return desc
}

// enumNote adds the values of an enum written as x-slopapi-enum to a
// description, for readers of the document.
func enumNote(desc string, values []any) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = fmt.Sprint(v)
	}
	note := "One of: " + strings.Join(parts, ", ")
	if desc == "" {
		return note
	}
	return desc + "\n\n" + note
}

// dropNull removes null from an enum, and the variable name paired with
// it.
// siblings copies the keywords of s, the schema at a use site, onto out:
// a description (unless out has one), default, example, enum, format and
// bounds.
func (c *converter) siblings(out *schema, s *oas.Schema) {
	if out.Description == "" {
		out.Description = s.Description
	}
	if s.Default != nil {
		out.Default = s.Default
	}
	if len(s.Examples) > 0 {
		out.Example = s.Examples[0]
	}
	if len(s.Enum) > 0 {
		out.Enum, out.EnumVarNames, out.Values = setEnum(s)
		if out.Values != nil {
			out.Description = enumNote(out.Description, out.Values)
		}
	}
	if s.Format != "" {
		out.Format = s.Format
	}
	for _, b := range []struct{ dst, src **float64 }{{&out.Minimum, &s.Minimum}, {&out.Maximum, &s.Maximum}} {
		if *b.src != nil {
			*b.dst = *b.src
		}
	}
	for _, b := range []struct{ dst, src **int }{{&out.MinLength, &s.MinLength}, {&out.MaxLength, &s.MaxLength}, {&out.MinItems, &s.MinItems}, {&out.MaxItems, &s.MaxItems}} {
		if *b.src != nil {
			*b.dst = *b.src
		}
	}
}

func hasBounds(s *schema) bool {
	return s.Minimum != nil || s.Maximum != nil || s.MinLength != nil || s.MaxLength != nil || s.MinItems != nil || s.MaxItems != nil
}

func dropNull(enum []any, names []string) ([]any, []string) {
	i := slices.Index(enum, any(nil))
	if i < 0 {
		return enum, names
	}
	enum = slices.Delete(slices.Clone(enum), i, i+1)
	if i < len(names) {
		names = slices.Delete(slices.Clone(names), i, i+1)
	}
	return enum, names
}

// esc escapes a JSON pointer token.
func esc(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
