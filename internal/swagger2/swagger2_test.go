package swagger2

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/novelai/slopapi/internal/oas"
)

// TestConvertSchemas writes the cases the end-to-end tests do not reach:
// an enum whose only value has no letters or digits (go-swagger would name
// its constant like the type), an enum beside a reference, a null in an
// enum with variable names, a response that offers JSON with a charset
// beside a file, and keywords beside a reference (a parameter's narrowed
// enum and default, a nullable reference with and without an enum, and a
// format and bound) that Swagger 2.0 would ignore beside $ref.
func TestConvertSchemas(t *testing.T) {
	str := oas.Types{"string"}
	props := &oas.Properties{}
	props.Set("narrowed", &oas.Schema{Ref: "#/components/schemas/Choice", Enum: []any{"a"}})
	five := 5.0
	null := &oas.Schema{Type: oas.Types{"null"}}
	props.Set("nullref", &oas.Schema{AnyOf: []*oas.Schema{{Ref: "#/components/schemas/Kind"}, null}})
	props.Set("nullenum", &oas.Schema{AnyOf: []*oas.Schema{{Ref: "#/components/schemas/Kind"}, null}, Enum: []any{"b", nil}})
	props.Set("bounded", &oas.Schema{Ref: "#/components/schemas/Count", Format: "int64", Minimum: &five})
	doc := &oas.Document{
		Info: oas.Info{Title: "T", Version: "1"},
		Paths: oas.Paths{"/x": {Get: &oas.Operation{OperationID: "X",
			Parameters: []*oas.Parameter{{Name: "k", In: "query", Schema: &oas.Schema{Ref: "#/components/schemas/Kind", Enum: []any{"b"}, Default: "b"}}},
			Responses: map[string]*oas.Response{"200": {
				Description: "a file or JSON",
				Content: map[string]*oas.MediaType{
					"application/json;charset=utf-8": {Schema: &oas.Schema{Ref: "#/components/schemas/Holder"}},
					"image/png":                      {Schema: &oas.Schema{Type: str, ContentMediaType: "image/png"}},
				},
			}}}}},
		Components: &oas.Components{Schemas: map[string]*oas.Schema{
			"Lone":   {Type: str, Enum: []any{"<"}},
			"Choice": {Type: oas.Types{"string", "null"}, Enum: []any{"a", nil, "b"}, EnumVarNames: []string{"ChoiceA", "ChoiceNull", "ChoiceB"}},
			"Holder": {Type: oas.Types{"object"}, Properties: props, Required: []string{"nullref"}},
			"Kind":   {Type: str, Enum: []any{"a", "b"}},
			"Count":  {Type: oas.Types{"integer"}},
		}},
	}
	out, err := Convert(doc)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Definitions map[string]map[string]any
		Paths       map[string]map[string]struct {
			Parameters []map[string]any
			Responses  map[string]struct {
				Schema map[string]any
			}
		}
	}
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	d := v.Definitions
	if d["Lone"]["enum"] != nil || fmt.Sprint(d["Lone"]["x-slopapi-enum"]) != "[<]" {
		t.Errorf("Lone: %v", d["Lone"])
	}
	if fmt.Sprint(d["Choice"]["enum"]) != "[a b]" || fmt.Sprint(d["Choice"]["x-enum-varnames"]) != "[ChoiceA ChoiceB]" {
		t.Errorf("Choice: %v", d["Choice"])
	}
	narrowed := d["Holder"]["properties"].(map[string]any)["narrowed"].(map[string]any)
	if narrowed["allOf"] == nil || fmt.Sprint(narrowed["enum"]) != "[a]" {
		t.Errorf("narrowed: %v", narrowed)
	}
	p := v.Paths["/x"]["get"].Parameters[0]
	if fmt.Sprint(p["enum"]) != "[b]" || p["default"] != "b" {
		t.Errorf("parameter beside a reference: %v", p)
	}
	h := d["Holder"]["properties"].(map[string]any)
	if r := h["nullref"].(map[string]any); r["$ref"] != "#/definitions/Kind" || r["x-nullable"] != true {
		t.Errorf("required nullable reference: %v", r)
	}
	if r := h["nullenum"].(map[string]any); r["allOf"] == nil || r["x-nullable"] != true || fmt.Sprint(r["enum"]) != "[b]" {
		t.Errorf("nullable narrowed reference: %v", r)
	}
	if r := h["bounded"].(map[string]any); r["allOf"] == nil || r["format"] != "int64" || r["minimum"] != 5.0 {
		t.Errorf("bounded reference: %v", r)
	}
	if ref := v.Paths["/x"]["get"].Responses["200"].Schema["$ref"]; ref != "#/definitions/Holder" {
		t.Errorf("the charset JSON schema was not kept: %v", v.Paths["/x"]["get"].Responses["200"].Schema)
	}
}
