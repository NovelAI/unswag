package apidocs

import (
	"net/http/httptest"
	"os"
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
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Petstore") || rec.Header().Get("ETag") == "" {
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
