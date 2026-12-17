// Package oas is the subset of the OpenAPI 3.1 document model that unswag
// emits and reads. Field order in the structs is the key order in the output.
package oas

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Version is the OpenAPI version unswag emits.
const Version = "3.1.0"

type Document struct {
	OpenAPI      string        `json:"openapi"`
	Info         Info          `json:"info"`
	ExternalDocs *ExternalDocs `json:"externalDocs,omitempty"`
	Servers      []Server      `json:"servers,omitempty"`
	Tags         []Tag         `json:"tags,omitempty"`
	Paths        Paths         `json:"paths"`
	Components   *Components   `json:"components,omitempty"`
	// Security applies to every operation without its own.
	Security []map[string][]string `json:"security,omitempty"`
}

type Info struct {
	Title          string   `json:"title"`
	Description    string   `json:"description,omitempty"`
	TermsOfService string   `json:"termsOfService,omitempty"`
	Contact        *Contact `json:"contact,omitempty"`
	License        *License `json:"license,omitempty"`
	Version        string   `json:"version"`
}

type Contact struct {
	Name  string `json:"name,omitempty"`
	URL   string `json:"url,omitempty"`
	Email string `json:"email,omitempty"`
}

type License struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

type ExternalDocs struct {
	Description string `json:"description,omitempty"`
	URL         string `json:"url"`
}

type Server struct {
	URL string `json:"url"`
}

type Tag struct {
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	ExternalDocs *ExternalDocs `json:"externalDocs,omitempty"`
}

// Paths maps a path template to its operations. encoding/json sorts map keys,
// which gives the deterministic lexicographic order unswag promises.
type Paths map[string]*PathItem

type PathItem struct {
	Get     *Operation `json:"get,omitempty"`
	Put     *Operation `json:"put,omitempty"`
	Post    *Operation `json:"post,omitempty"`
	Delete  *Operation `json:"delete,omitempty"`
	Options *Operation `json:"options,omitempty"`
	Head    *Operation `json:"head,omitempty"`
	Patch   *Operation `json:"patch,omitempty"`
	Trace   *Operation `json:"trace,omitempty"`
}

// Methods lists the methods in output order.
var Methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// Op returns a pointer to the operation slot for method.
func (p *PathItem) Op(method string) **Operation {
	switch method {
	case "get":
		return &p.Get
	case "put":
		return &p.Put
	case "post":
		return &p.Post
	case "delete":
		return &p.Delete
	case "options":
		return &p.Options
	case "head":
		return &p.Head
	case "patch":
		return &p.Patch
	case "trace":
		return &p.Trace
	}
	return nil
}

type Operation struct {
	Tags        []string             `json:"tags,omitempty"`
	Summary     string               `json:"summary,omitempty"`
	Description string               `json:"description,omitempty"`
	OperationID string               `json:"operationId"`
	Parameters  []*Parameter         `json:"parameters,omitempty"`
	RequestBody *RequestBody         `json:"requestBody,omitempty"`
	Responses   map[string]*Response `json:"responses"`
	Deprecated  bool                 `json:"deprecated,omitempty"`
	// Security is nil to inherit the document's requirements; an empty,
	// non-nil list means none (written as []).
	Security []map[string][]string `json:"security,omitzero"`
	// DefaultID reports that OperationID is the Go function name, not an
	// @ID. It is not written; the Swagger 2.0 output leaves such IDs out,
	// as swag does.
	DefaultID bool `json:"-"`
	// Produces is the produces list of a Swagger 2.0 operation, which
	// the client's go-swagger compatibility mode sends as Accept, one
	// header value per media type, as go-openapi's runtime does.
	Produces []string `json:"x-unswag-produces,omitempty"`
}

type Parameter struct {
	Name        string  `json:"name"`
	In          string  `json:"in"`
	Description string  `json:"description,omitempty"`
	Required    bool    `json:"required,omitempty"`
	Schema      *Schema `json:"schema"`
	// Explode false sends a query array as one comma-separated value
	// (swag's collectionFormat(csv)); unset is OpenAPI's default, repeated
	// parameters.
	Explode *bool `json:"explode,omitempty"`
}

type RequestBody struct {
	Description string                `json:"description,omitempty"`
	Required    bool                  `json:"required,omitempty"`
	Content     map[string]*MediaType `json:"content"`
	// Name is the @Param name of a body parameter, which a Swagger 2.0 body
	// parameter carries and code generators use for the field name.
	Name string `json:"x-codegen-request-body-name,omitempty"`
}

type Response struct {
	Description string `json:"description"`
	// Failure marks a "default" response documented with @Failure: it
	// describes errors only, so clients do not decode it as success.
	Failure bool                  `json:"x-unswag-failure,omitempty"`
	Headers map[string]*Header    `json:"headers,omitempty"`
	Content map[string]*MediaType `json:"content,omitempty"`
}

type Header struct {
	Description string  `json:"description,omitempty"`
	Schema      *Schema `json:"schema"`
}

type MediaType struct {
	Schema *Schema `json:"schema,omitempty"`
	// Encoding describes form fields; unswag writes only
	// {style: form, explode: false}, a comma-separated array field.
	Encoding map[string]*Encoding `json:"encoding,omitempty"`
}

type Encoding struct {
	Style   string `json:"style,omitempty"`
	Explode *bool  `json:"explode,omitempty"`
}

type Components struct {
	Schemas         map[string]*Schema         `json:"schemas,omitempty"`
	SecuritySchemes map[string]*SecurityScheme `json:"securitySchemes,omitempty"`
}

type SecurityScheme struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Name        string `json:"name,omitempty"`
	In          string `json:"in,omitempty"`
	Scheme      string `json:"scheme,omitempty"`
}

// Schema is a JSON Schema 2020-12 subset.
type Schema struct {
	Ref              string      `json:"$ref,omitempty"`
	Type             Types       `json:"type,omitempty"`
	Format           string      `json:"format,omitempty"`
	ContentEncoding  string      `json:"contentEncoding,omitempty"`
	ContentMediaType string      `json:"contentMediaType,omitempty"`
	Description      string      `json:"description,omitempty"`
	Properties       *Properties `json:"properties,omitempty"`
	Required         []string    `json:"required,omitempty"`
	// Present lists the properties encoding/json always writes (no
	// omitempty or omitzero, not promoted through an embedded pointer).
	// gen sets it; it is not part of the document.
	Present              []string  `json:"-"`
	Items                *Schema   `json:"items,omitempty"`
	AdditionalProperties *Schema   `json:"additionalProperties,omitempty"`
	AnyOf                []*Schema `json:"anyOf,omitempty"`
	Enum                 []any     `json:"enum,omitempty"`
	Default              any       `json:"default,omitempty"`
	Examples             []any     `json:"examples,omitempty"`
	Minimum              *float64  `json:"minimum,omitempty"`
	Maximum              *float64  `json:"maximum,omitempty"`
	MinLength            *int      `json:"minLength,omitempty"`
	MaxLength            *int      `json:"maxLength,omitempty"`
	MinItems             *int      `json:"minItems,omitempty"`
	MaxItems             *int      `json:"maxItems,omitempty"`
	EnumVarNames         []string  `json:"x-enum-varnames,omitempty"`
	// GoSwagger is how go-swagger renders this schema as a struct field,
	// written by the Swagger 2.0 conversion for the client's go-swagger
	// compatibility mode.
	GoSwagger *GoSwaggerField `json:"x-unswag-goswagger,omitempty"`
}

// GoSwaggerField records how go-swagger v0.33.1 renders a property as a
// struct field: whether its Go type is a pointer, which depends on whether
// the property is required, and whether its json tag has omitempty when it
// is optional. A required field never has omitempty.
type GoSwaggerField struct {
	PointerRequired bool `json:"pointerRequired"`
	PointerOptional bool `json:"pointerOptional"`
	OmitEmpty       bool `json:"omitEmpty"`
	// Order is the property's x-order, which sorts fields before the JSON
	// names do.
	Order *float64 `json:"order,omitempty"`
}

// RefName returns the component name of a local $ref, or "".
// RefName returns the component name a local reference names, with JSON
// pointer escapes decoded (~1 is "/", ~0 is "~").
func (s *Schema) RefName() string {
	const p = "#/components/schemas/"
	if len(s.Ref) > len(p) && s.Ref[:len(p)] == p {
		return strings.ReplaceAll(strings.ReplaceAll(s.Ref[len(p):], "~1", "/"), "~0", "~")
	}
	return ""
}

// Types is the JSON Schema "type" keyword: a single string or an array.
type Types []string

func (t Types) MarshalJSON() ([]byte, error) {
	if len(t) == 1 {
		return json.Marshal(t[0])
	}
	return json.Marshal([]string(t))
}

func (t *Types) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*t = Types{s}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(t))
}

// NonNull returns the single non-"null" type, or "" if there is none or
// more than one.
func (t Types) NonNull() string {
	out := ""
	for _, x := range t {
		if x == "null" {
			continue
		}
		if out != "" {
			return ""
		}
		out = x
	}
	return out
}

// Properties is an insertion-ordered map of property schemas.
type Properties struct {
	Keys []string
	Map  map[string]*Schema
}

func (p *Properties) Set(k string, s *Schema) {
	if p.Map == nil {
		p.Map = map[string]*Schema{}
	}
	if _, ok := p.Map[k]; !ok {
		p.Keys = append(p.Keys, k)
	}
	p.Map[k] = s
}

func (p *Properties) Len() int {
	if p == nil {
		return 0
	}
	return len(p.Keys)
}

func (p *Properties) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range p.Keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, err := marshal(k) // no HTML escaping, like the rest of the document
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		vb, err := marshal(p.Map[k])
		if err != nil {
			return nil, err
		}
		b.Write(vb)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (p *Properties) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return fmt.Errorf("properties: want object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		k := tok.(string)
		var s Schema
		if err := dec.Decode(&s); err != nil {
			return err
		}
		p.Set(k, &s)
	}
	_, err = dec.Token()
	return err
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

// Encode returns the canonical serialization: 2-space indented JSON with a
// trailing newline and no HTML escaping.
func Encode(d *Document) ([]byte, error) {
	raw, err := marshal(d)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// Decode parses a document. Numbers in enum, default and examples are kept
// as json.Number, so int64 values above 2^53 survive.
func Decode(b []byte) (*Document, error) {
	var d Document
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&d); err != nil {
		return nil, err
	}
	// More misses a stray ] or }; a second Decode must reach EOF.
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, fmt.Errorf("data after the JSON document at offset %d", dec.InputOffset())
	}
	return &d, nil
}

// SortedKeys returns the keys of m in lexicographic order.
func SortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
