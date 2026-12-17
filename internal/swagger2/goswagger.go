package swagger2

import (
	"encoding/json"
	"strings"
)

// This file ports how go-swagger v0.33.1 renders a schema property as a
// struct field, for the client's go-swagger compatibility mode. The rules
// come from go-swagger's generator/types.go (nullableBool, nullableNumber,
// nullableString, nullableStrfmt, isNullable, resolveSchemaRef,
// setIsEmptyOmitted) and generator/structs.go (renderMarshalTag):
//
//   - the field is a pointer when the schema is "nullable" in go-swagger's
//     sense, which for scalars depends on required, readOnly, default and
//     bounds, and for objects with properties is always true; arrays and
//     maps are never pointers;
//   - the json tag has omitempty when the property is optional and empty
//     values are omitted, which is the default for everything but an array
//     that is not a named definition; x-omitempty overrides it.
//
// x-nullable and x-isnullable override the computed pointer rule.

// withGoSwaggerField returns the converted property conv with its
// x-unswag-goswagger rendering, computed from the raw Swagger 2.0 property.
func (u *upgrader) withGoSwaggerField(conv map[string]any, raw any) map[string]any {
	p := obj(raw)
	if p == nil {
		return conv
	}
	out := make(map[string]any, len(conv)+1)
	for k, v := range conv {
		out[k] = v
	}
	field := map[string]any{
		"pointerRequired": u.goswaggerPointer(p, true, 0),
		"pointerOptional": u.goswaggerPointer(p, false, 0),
		"omitEmpty":       u.goswaggerOmitEmpty(p),
	}
	if order, ok := p["x-order"].(json.Number); ok {
		field["order"] = order
	}
	out["x-unswag-goswagger"] = field
	return out
}

// target returns the definition a $ref names, following references to
// references, or nil.
func (u *upgrader) target(p map[string]any) map[string]any {
	for range 16 {
		ref, ok := p["$ref"].(string)
		if !ok {
			return p
		}
		name, local := strings.CutPrefix(ref, "#/definitions/")
		if !local {
			return nil
		}
		p = obj(obj(u.doc["definitions"])[unescapeRef(name)])
		if p == nil {
			return nil
		}
	}
	return nil
}

// goswaggerPointer reports whether go-swagger renders p as a pointer field.
func (u *upgrader) goswaggerPointer(p map[string]any, required bool, depth int) bool {
	if _, isRef := p["$ref"].(string); isRef {
		t := u.target(p)
		if t == nil || depth > 16 {
			return false
		}
		// resolveSchemaRef resolves the target with the property's
		// requiredness, then makes it nullable if the target itself is.
		if v, ok := nullableOverride(p); ok {
			return v && !isArrayOrMap(t)
		}
		return u.goswaggerPointer(t, required, depth+1) || (!isArrayOrMap(t) && objectNullable(t))
	}
	if isArrayOrMap(p) {
		return false
	}
	typ, _ := p["type"].(string)
	format, _ := p["format"].(string)
	switch {
	case typ == "file":
		return false
	case typ == "string" && format != "" && strfmtFormats[strings.ReplaceAll(format, "-", "")]:
		return nullableStrfmt(p, required)
	case typ == "string":
		return nullableString(p, required)
	case typ == "integer" || typ == "number":
		return nullableNumber(p, required)
	case typ == "boolean":
		return nullableBool(p, required)
	}
	// An object or a composition: isNullable, or required.
	if v, ok := nullableOverride(p); ok {
		return v
	}
	if len(obj(p["properties"])) == 0 && len(arr(p["allOf"])) == 0 {
		return false // interface{}: never a pointer
	}
	return true
}

// goswaggerOmitEmpty reports whether an optional p has omitempty.
func (u *upgrader) goswaggerOmitEmpty(p map[string]any) bool {
	if v, ok := p["x-omitempty"].(bool); ok {
		return v
	}
	if _, isRef := p["$ref"].(string); isRef {
		t := u.target(p)
		if t == nil {
			return true
		}
		if v, ok := t["x-omitempty"].(bool); ok {
			return v
		}
		return true // a named definition, an array one included, is aliased
	}
	return p["type"] != "array"
}

func isArrayOrMap(p map[string]any) bool {
	if p["type"] == "array" {
		return true
	}
	_, isMap := p["additionalProperties"].(map[string]any)
	ap, _ := p["additionalProperties"].(bool)
	return (isMap || ap) && len(obj(p["properties"])) == 0
}

// objectNullable is go-swagger's isNullable: an override, or an object with
// properties, or a composition.
func objectNullable(p map[string]any) bool {
	if v, ok := nullableOverride(p); ok {
		return v
	}
	return len(obj(p["properties"])) > 0 || len(arr(p["allOf"])) > 0
}

// nullableOverride returns x-isnullable or x-nullable when one is a
// boolean; x-isnullable is checked first, as isNullableOverride does.
func nullableOverride(p map[string]any) (bool, bool) {
	if v, ok := p["x-isnullable"].(bool); ok {
		return v, true
	}
	if v, ok := p["x-nullable"].(bool); ok {
		return v, true
	}
	return false, false
}

// nullableExtension is go-swagger's nullableExtension: x-nullable first,
// then x-isnullable.
func nullableExtension(p map[string]any) (bool, bool) {
	if v, ok := p["x-nullable"].(bool); ok {
		return v, true
	}
	if v, ok := p["x-isnullable"].(bool); ok {
		return v, true
	}
	return false, false
}

func readOnly(p map[string]any) bool { v, _ := p["readOnly"].(bool); return v }

// hasDefault is go-swagger's "Default != nil && !swag.IsZero(Default)".
func hasDefault(p map[string]any) bool {
	d, ok := p["default"]
	if !ok || d == nil {
		return false
	}
	switch d := d.(type) {
	case string:
		return d != ""
	case bool:
		return d
	case json.Number:
		f, err := d.Float64()
		return err != nil || f != 0
	case []any:
		return len(d) > 0
	case map[string]any:
		return len(d) > 0
	}
	return true
}

func number(p map[string]any, k string) (float64, bool) {
	n, ok := p[k].(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}

func nullableBool(p map[string]any, required bool) bool {
	if v, ok := nullableExtension(p); ok {
		return v
	}
	_, def := p["default"]
	def = def && p["default"] != nil
	req := required && !def && !readOnly(p)
	opt := !required && (def || readOnly(p))
	return req || opt
}

func nullableNumber(p map[string]any, required bool) bool {
	if v, ok := nullableExtension(p); ok {
		return v
	}
	min, hasMin := number(p, "minimum")
	max, hasMax := number(p, "maximum")
	exMin, _ := p["exclusiveMinimum"].(bool)
	exMax, _ := p["exclusiveMaximum"].(bool)
	isMin := hasMin && (min != 0 || exMin)
	bcMin := hasMin && min == 0 && !exMin
	isMax := !hasMin && hasMax && (max != 0 || exMax)
	bcMax := hasMax && max == 0 && !exMax
	isMinMax := hasMin && hasMax && min < max
	bcMinMax := hasMin && hasMax && min < 0 && 0 < max
	return !readOnly(p) && (required || (hasDefault(p) && !isMin && !isMax && !isMinMax) || bcMin || bcMax || bcMinMax)
}

func nullableString(p map[string]any, required bool) bool {
	if v, ok := nullableExtension(p); ok {
		return v
	}
	minLen, hasMinLen := number(p, "minLength")
	isMin := hasMinLen && minLen != 0
	bcMin := hasMinLen && minLen == 0
	return !readOnly(p) && (required || (hasDefault(p) && !isMin) || bcMin)
}

func nullableStrfmt(p map[string]any, required bool) bool {
	notBinary := p["format"] != "binary"
	if v, ok := nullableExtension(p); ok && notBinary {
		return v
	}
	return notBinary && !readOnly(p) && (required || hasDefault(p))
}

// strfmtFormats are the string formats go-swagger maps to a type of its
// own (formatMapping["string"] in generator/formats.go), with dashes
// removed as resolveFormat removes them.
var strfmtFormats = map[string]bool{
	"char": true, "binary": true, "byte": true, "creditcard": true, "date": true, "datetime": true,
	"duration": true, "email": true, "hexcolor": true, "hostname": true, "ipv4": true, "ipv6": true,
	"isbn": true, "isbn10": true, "isbn13": true, "mac": true, "bsonobjectid": true, "objectid": true,
	"ObjectId": true, "password": true, "rgbcolor": true, "ssn": true, "uri": true, "uuid": true,
	"uuid3": true, "uuid4": true, "uuid5": true, "ulid": true, "file": true,
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}
