package migrate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/novelai/slopapi/internal/oas"
)

// swagger2 is the part of a Swagger 2.0 document the comparison reads.
// Path items are decoded by hand: besides methods they may hold "parameters"
// shared by every operation, and parameters may be $refs to #/parameters.
type swagger2 struct {
	Paths       map[string]map[string]json.RawMessage `json:"paths"`
	Parameters  map[string]swParam                    `json:"parameters"`
	Definitions map[string]swSchema                   `json:"definitions"`
}

type swParam struct {
	Ref      string    `json:"$ref"`
	Name     string    `json:"name"`
	In       string    `json:"in"`
	Required bool      `json:"required"`
	Schema   *swSchema `json:"schema"`
	Type     string    `json:"type"`
	// CollectionFormat is how an array parameter is sent; swag writes csv
	// when the annotation sets none.
	CollectionFormat string `json:"collectionFormat"`
	Items            *struct {
		Type string `json:"type"`
	} `json:"items"`
}

type swOp struct {
	Parameters []swParam `json:"parameters"`
	Responses  map[string]struct {
		Schema *swSchema `json:"schema"`
	} `json:"responses"`
}

type swSchema struct {
	Ref        string              `json:"$ref"`
	Type       string              `json:"type"`
	Items      *swSchema           `json:"items"`
	Properties map[string]swSchema `json:"properties"`
	Enum       []any               `json:"enum"`
}

func (s *swSchema) label() string {
	if s == nil {
		return "-"
	}
	if s.Ref != "" {
		return s.Ref[strings.LastIndexByte(s.Ref, '/')+1:]
	}
	if s.Type == "array" && s.Items != nil {
		return "[]" + s.Items.label()
	}
	if s.Type == "file" {
		return "binary"
	}
	if s.Type == "" {
		return "any"
	}
	return s.Type
}

func label(s *oas.Schema) string {
	if s == nil {
		return "-"
	}
	if n := s.RefName(); n != "" {
		return n
	}
	for _, a := range s.AnyOf {
		if a.Ref != "" {
			return label(a)
		}
	}
	t := s.Type.NonNull()
	switch {
	case t == "array":
		return "[]" + label(s.Items)
	case t == "string" && s.ContentMediaType != "":
		return "binary"
	case t == "":
		return "any"
	}
	return t
}

// unmarshal decodes numbers as json.Number, so integers above 2^53 compare
// exactly with the slopapi document's.
func unmarshal(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d.Decode(v)
}

// Compare reports semantic differences between a swag Swagger 2.0 document
// and a slopapi document: operations, parameters, request bodies, response
// codes and schemas, and component names and property names. Each returned
// line is one difference.
func Compare(old []byte, doc *oas.Document) ([]string, error) {
	var sw swagger2
	if err := unmarshal(old, &sw); err != nil {
		return nil, fmt.Errorf("reading swagger 2.0 document: %v", err)
	}
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	type key struct{ path, method string }
	oldOps := map[key]swOp{}
	resolve := func(ps []swParam) []swParam {
		out := make([]swParam, 0, len(ps))
		for _, p := range ps {
			if name, ok := strings.CutPrefix(p.Ref, "#/parameters/"); ok {
				p = sw.Parameters[name]
			}
			out = append(out, p)
		}
		return out
	}
	for p, item := range sw.Paths {
		var shared []swParam
		if raw, ok := item["parameters"]; ok {
			if err := unmarshal(raw, &shared); err != nil {
				return nil, fmt.Errorf("reading swagger 2.0 document: %s parameters: %v", p, err)
			}
		}
		for m, raw := range item {
			if !slices.Contains(oas.Methods, m) {
				continue
			}
			var op swOp
			if err := unmarshal(raw, &op); err != nil {
				return nil, fmt.Errorf("reading swagger 2.0 document: %s %s: %v", m, p, err)
			}
			op.Parameters = append(resolve(shared), resolve(op.Parameters)...)
			oldOps[key{p, m}] = op
		}
	}
	newOps := map[key]*oas.Operation{}
	for p, item := range doc.Paths {
		for _, m := range oas.Methods {
			if op := *item.Op(m); op != nil {
				newOps[key{p, m}] = op
			}
		}
	}
	var keys []key
	for k := range oldOps {
		keys = append(keys, k)
	}
	for k := range newOps {
		if _, ok := oldOps[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].path != keys[j].path {
			return keys[i].path < keys[j].path
		}
		return keys[i].method < keys[j].method
	})
	for _, k := range keys {
		name := strings.ToUpper(k.method) + " " + k.path
		o, inOld := oldOps[k]
		n, inNew := newOps[k]
		switch {
		case !inNew:
			add("%s: only in the swag spec", name)
			continue
		case !inOld:
			add("%s: only in the slopapi spec", name)
			continue
		}
		// swag lists form fields as formData parameters; slopapi puts them
		// in an object request body. Both are compared as form(fields).
		var oldParams, newParams, oldForm []string
		oldBody, newBody := "-", "-"
		for _, p := range o.Parameters {
			switch p.In {
			case "body":
				oldBody = p.Schema.label()
				continue
			case "formData":
				label := fmt.Sprintf("%s required=%t", p.Name, p.Required)
				if p.Type == "array" && (p.Items == nil || p.Items.Type != "file") {
					cf := p.CollectionFormat
					if cf == "" {
						cf = "csv"
					}
					label += " " + cf
				}
				oldForm = append(oldForm, label)
				continue
			}
			label := fmt.Sprintf("%s %s required=%t", p.In, p.Name, p.Required)
			if p.In == "query" && p.Type == "array" {
				cf := p.CollectionFormat
				if cf == "" {
					cf = "csv"
				}
				label += " " + cf
			}
			oldParams = append(oldParams, label)
		}
		if len(oldForm) > 0 {
			sort.Strings(oldForm)
			oldBody = "form(" + strings.Join(oldForm, ", ") + ")"
		}
		for _, p := range n.Parameters {
			label := fmt.Sprintf("%s %s required=%t", p.In, p.Name, p.Required)
			if p.In == "query" && p.Schema != nil && p.Schema.Type.NonNull() == "array" {
				if p.Explode != nil && !*p.Explode {
					label += " csv"
				} else {
					label += " multi"
				}
			}
			newParams = append(newParams, label)
		}
		if n.RequestBody != nil {
			if m := formBody(n.RequestBody.Content); m != nil {
				var fields []string
				for _, k := range m.Schema.Properties.Keys {
					label := fmt.Sprintf("%s required=%t", k, slices.Contains(m.Schema.Required, k))
					if ps := m.Schema.Properties.Map[k]; ps != nil && ps.Type.NonNull() == "array" && (ps.Items == nil || ps.Items.ContentMediaType == "") {
						if e := m.Encoding[k]; e != nil && e.Explode != nil && !*e.Explode {
							label += " csv"
						} else {
							label += " multi"
						}
					}
					fields = append(fields, label)
				}
				sort.Strings(fields)
				newBody = "form(" + strings.Join(fields, ", ") + ")"
			} else if m := firstJSON(n.RequestBody.Content); m != nil {
				newBody = label(m.Schema)
			}
		}
		for _, p := range diff(oldParams, newParams) {
			add("%s: parameter %s", name, p)
		}
		if oldBody != newBody {
			add("%s: body %s -> %s", name, oldBody, newBody)
		}
		codes := map[string]bool{}
		for c := range o.Responses {
			codes[c] = true
		}
		for c := range n.Responses {
			codes[c] = true
		}
		for _, c := range oas.SortedKeys(codes) {
			or, inO := o.Responses[c]
			nr, inN := n.Responses[c]
			switch {
			case !inN:
				add("%s: response %s only in the swag spec", name, c)
			case !inO:
				add("%s: response %s only in the slopapi spec", name, c)
			default:
				var labels []string
				for _, m := range oas.SortedKeys(nr.Content) {
					labels = append(labels, label(nr.Content[m].Schema))
				}
				ol := or.Schema.label()
				if or.Schema == nil && len(labels) == 0 {
					continue
				}
				if !slices.Contains(labels, ol) {
					add("%s: response %s %s -> %s", name, c, ol, strings.Join(labels, " | "))
				}
			}
		}
	}

	var newDefs map[string]*oas.Schema
	if doc.Components != nil {
		newDefs = doc.Components.Schemas
	}
	names := map[string]bool{}
	for n := range sw.Definitions {
		names[n] = true
	}
	for n := range newDefs {
		names[n] = true
	}
	for _, n := range oas.SortedKeys(names) {
		od, inO := sw.Definitions[n]
		nd, inN := newDefs[n]
		switch {
		case !inN:
			add("schema %s: only in the swag spec", n)
		case !inO:
			add("schema %s: only in the slopapi spec", n)
		default:
			var op, np []string
			for p := range od.Properties {
				op = append(op, p)
			}
			if nd.Properties != nil {
				np = nd.Properties.Keys
			}
			for _, d := range diff(op, np) {
				add("schema %s: property %s", n, d)
			}
			if len(od.Enum) > 0 || len(nd.Enum) > 0 {
				ob, _ := json.Marshal(od.Enum)
				nb, _ := json.Marshal(nd.Enum)
				if !bytes.Equal(ob, nb) { // numbers compared exactly, also above 2^53
					add("schema %s: enum %v -> %v", n, od.Enum, nd.Enum)
				}
			}
		}
	}
	return out, nil
}

func formBody(c map[string]*oas.MediaType) *oas.MediaType {
	for _, k := range []string{"multipart/form-data", "application/x-www-form-urlencoded"} {
		if m := c[k]; m != nil && m.Schema != nil && m.Schema.Properties != nil {
			return m
		}
	}
	return nil
}

func firstJSON(c map[string]*oas.MediaType) *oas.MediaType {
	if m := c["application/json"]; m != nil {
		return m
	}
	for _, k := range oas.SortedKeys(c) {
		return c[k]
	}
	return nil
}

// diff returns "-x" for items only in a and "+x" for items only in b.
func diff(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, "-"+x)
		}
	}
	for _, x := range b {
		if !slices.Contains(a, x) {
			out = append(out, "+"+x)
		}
	}
	sort.Strings(out)
	return out
}
