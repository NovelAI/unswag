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
// enum with variable names, and a response that offers JSON with a charset
// beside a file.
func TestConvertSchemas(t *testing.T) {
	str := oas.Types{"string"}
	props := &oas.Properties{}
	props.Set("narrowed", &oas.Schema{Ref: "#/components/schemas/Choice", Enum: []any{"a"}})
	doc := &oas.Document{
		Info: oas.Info{Title: "T", Version: "1"},
		Paths: oas.Paths{"/x": {Get: &oas.Operation{OperationID: "X", Responses: map[string]*oas.Response{"200": {
			Description: "a file or JSON",
			Content: map[string]*oas.MediaType{
				"application/json;charset=utf-8": {Schema: &oas.Schema{Ref: "#/components/schemas/Holder"}},
				"image/png":                      {Schema: &oas.Schema{Type: str, ContentMediaType: "image/png"}},
			},
		}}}}},
		Components: &oas.Components{Schemas: map[string]*oas.Schema{
			"Lone":   {Type: str, Enum: []any{"<"}},
			"Choice": {Type: oas.Types{"string", "null"}, Enum: []any{"a", nil, "b"}, EnumVarNames: []string{"ChoiceA", "ChoiceNull", "ChoiceB"}},
			"Holder": {Type: oas.Types{"object"}, Properties: props},
		}},
	}
	out, err := Convert(doc)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Definitions map[string]map[string]any
		Paths       map[string]map[string]struct {
			Responses map[string]struct {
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
	if ref := v.Paths["/x"]["get"].Responses["200"].Schema["$ref"]; ref != "#/definitions/Holder" {
		t.Errorf("the charset JSON schema was not kept: %v", v.Paths["/x"]["get"].Responses["200"].Schema)
	}
}
