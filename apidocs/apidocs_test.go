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
