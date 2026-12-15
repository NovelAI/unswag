// Package jsontree parses a JSON document once into a generic tree that the
// client generator's steps share: tag filtering, Swagger 2.0 conversion,
// validation and building the typed OpenAPI document.
//
// Objects are map[string]any, arrays []any, numbers json.Number, and the
// other values string, bool and nil. A map does not keep key order, so the
// tree records the order of the objects whose order matters, the values of
// "properties", which decide the field order of generated structs.
package jsontree

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"reflect"
	"slices"
)

// Tree is a parsed document.
type Tree struct {
	Root  map[string]any
	order map[uintptr][]string
}

// Keys returns the keys of m in document order when the tree recorded it,
// and sorted otherwise.
func (t *Tree) Keys(m map[string]any) []string {
	if keys, ok := t.order[id(m)]; ok && len(keys) == len(m) {
		return keys
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// SetOrder records the key order of m, an object built after parsing.
func (t *Tree) SetOrder(m map[string]any, keys []string) {
	t.order[id(m)] = keys
}

func id(m map[string]any) uintptr { return reflect.ValueOf(m).Pointer() }

// KeepOp reports whether to keep an operation, given its raw JSON. Parse
// calls it for every operation object under paths, before building it, so
// operations it drops cost a scan and no allocations.
type KeepOp func(raw []byte) bool

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// Parse parses a document whose root is an object. keep may be nil.
func Parse(data []byte, keep KeepOp) (*Tree, error) {
	t := &Tree{order: map[uintptr][]string{}}
	p := &parser{t: t, dec: jsontext.NewDecoder(bytes.NewReader(data)), keep: keep}
	root, err := p.value(nil)
	if err != nil {
		return nil, err
	}
	if _, err := p.dec.ReadToken(); err != io.EOF {
		return nil, fmt.Errorf("data after the JSON document at offset %d", p.dec.InputOffset())
	}
	m, ok := root.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the document must be a JSON object")
	}
	t.Root = m
	return t, nil
}

type parser struct {
	t    *Tree
	dec  *jsontext.Decoder
	keep KeepOp
}

// value parses the next value; path holds the keys from the root, which
// decides where operations are and which objects keep their order.
func (p *parser) value(path []string) (any, error) {
	switch p.dec.PeekKind() {
	case '{':
		if _, err := p.dec.ReadToken(); err != nil {
			return nil, err
		}
		m := map[string]any{}
		var keys []string
		ordered := len(path) > 0 && path[len(path)-1] == "properties"
		isPathItem := len(path) == 2 && path[0] == "paths"
		for p.dec.PeekKind() != '}' {
			tok, err := p.dec.ReadToken()
			if err != nil {
				return nil, err
			}
			k := tok.String()
			if isPathItem && p.keep != nil && slices.Contains(methods, k) {
				raw, err := p.dec.ReadValue()
				if err != nil {
					return nil, err
				}
				if !p.keep(raw) {
					continue
				}
				v, err := Parse(raw, nil)
				if err != nil {
					return nil, err
				}
				for oid, order := range v.order {
					p.t.order[oid] = order
				}
				m[k] = v.Root
				continue
			}
			v, err := p.value(append(path, k))
			if err != nil {
				return nil, err
			}
			if ordered {
				keys = append(keys, k)
			}
			m[k] = v
		}
		if _, err := p.dec.ReadToken(); err != nil {
			return nil, err
		}
		if ordered {
			p.t.order[id(m)] = keys
		}
		return m, nil
	case '[':
		if _, err := p.dec.ReadToken(); err != nil {
			return nil, err
		}
		a := []any{}
		for p.dec.PeekKind() != ']' {
			v, err := p.value(append(path, "[]"))
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		if _, err := p.dec.ReadToken(); err != nil {
			return nil, err
		}
		return a, nil
	case 0:
		_, err := p.dec.ReadToken() // reports the syntax error or EOF
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	raw, err := p.dec.ReadValue()
	if err != nil {
		return nil, err
	}
	switch raw.Kind() {
	case '"':
		b, err := jsontext.AppendUnquote(nil, raw)
		if err != nil {
			return nil, err
		}
		return string(b), nil
	case '0':
		return json.Number(raw), nil
	case 't':
		return true, nil
	case 'f':
		return false, nil
	}
	return nil, nil
}
