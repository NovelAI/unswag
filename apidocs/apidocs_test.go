package apidocs

import (
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestNew serves the petstore document and refuses documents it cannot
// render: malformed JSON and a Swagger 2.0 document. Routing, ETags and
// mounting are tested end to end in testdata/projects/petstore/e2e.
func TestNew(t *testing.T) {
	spec, err := os.ReadFile("../testdata/projects/petstore/want/docs/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(spec)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Petstore") || rec.Header().Get("ETag") == "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("page: %d %q", rec.Code, rec.Header())
	}
	for name, bad := range map[string]string{
		"malformed":   `{"openapi":`,
		"swagger 2.0": `{"swagger": "2.0", "info": {"title": "T", "version": "1"}, "paths": {}}`,
	} {
		if _, err := New([]byte(bad)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestNewEscapes renders a document with an HTML payload in every string
// the page shows, including the schema type and a response code. The page
// keeps its own two script elements and gains no element from the document.
func TestNewEscapes(t *testing.T) {
	x := `"'><img src=x onerror=alert(1)><script>alert(2)</script>`
	q := strconv.Quote(x)
	spec := `{"openapi": "3.1.0", "info": {"title": ` + q + `, "version": ` + q + `, "description": ` + q + `,
	  "contact": {"name": ` + q + `, "url": "javascript:alert(3)"}},
	  "externalDocs": {"url": "javascript:alert(4)", "description": ` + q + `},
	  "servers": [{"url": ` + q + `}], "tags": [{"name": ` + q + `, "description": ` + q + `}],
	  "paths": {"/p": {"get": {"operationId": ` + q + `, "summary": ` + q + `, "tags": [` + q + `],
	    "parameters": [{"name": ` + q + `, "in": "query", "description": ` + q + `,
	      "schema": {"type": ` + q + `, "format": ` + q + `, "enum": [` + q + `], "default": ` + q + `}}],
	    "responses": {` + q + `: {"description": ` + q + `}, "\"<a": {"description": "d"}}}}},
	  "components": {"schemas": {` + q + `: {"type": "object", "description": ` + q + `, "properties": {` + q + `: {"type": [` + q + `, "null"]}}}},
	    "securitySchemes": {` + q + `: {"type": "apiKey", "in": ` + q + `, "name": ` + q + `, "description": ` + q + `}}}}`
	h, err := New([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	page := rec.Body.String()
	if n := strings.Count(page, "<script"); n != 2 || strings.Contains(page, "<img") || strings.Contains(page, `href="javascript:`) || strings.Contains(page, `s"xx`) {
		t.Errorf("the document's strings became markup (%d script elements):\n%s", n, page)
	}
}

// TestWithSwagger2 serves the Swagger 2.0 form as swagger.json and as
// doc.json only when it is given, and refuses a document that is not
// Swagger 2.0.
func TestWithSwagger2(t *testing.T) {
	spec, err := os.ReadFile("../testdata/projects/petstore/want/docs/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	v2, err := os.ReadFile("../testdata/projects/petstore/want/docs/swagger.json")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := New(spec)
	if err != nil {
		t.Fatal(err)
	}
	with, err := New(spec, WithSwagger2(v2))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/swagger.json", "/doc.json"} {
		rec := httptest.NewRecorder()
		with.ServeHTTP(rec, httptest.NewRequest("GET", name, nil))
		if rec.Code != 200 || rec.Body.String() != string(v2) || rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %q", name, rec.Code, rec.Header().Get("Content-Type"))
		}
		rec = httptest.NewRecorder()
		plain.ServeHTTP(rec, httptest.NewRequest("GET", name, nil))
		if rec.Code != 404 {
			t.Errorf("%s without WithSwagger2: %d, want 404", name, rec.Code)
		}
	}
	if _, err := New(spec, WithSwagger2(spec)); err == nil || !strings.Contains(err.Error(), "Swagger 2.0") {
		t.Errorf("an OpenAPI 3.1 document as Swagger 2.0: %v", err)
	}
}
