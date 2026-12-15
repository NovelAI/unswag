// Package e2e runs the petstore API behind its generated docs handler and
// calls every operation through the generated client. unswag's own tests
// copy this module, run `unswag gen` and `unswag client` on the copy, and
// then run `go test` here.
package e2e

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"example.com/petstore/api"
	"example.com/petstore/api/docs"
	"example.com/petstore/client/petclient"
)

func TestPetstore(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/", api.NewHandler())
	mux.Handle("/docs/", http.StripPrefix("/docs", docs.Handler()))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := t.Context()

	anon := petclient.New(srv.URL + "/")

	// An unauthenticated call fails with the documented error type.
	_, err := anon.ListPets(ctx, petclient.ListPetsParams{})
	wantAPIError(t, err, 401, "unauthorized")

	// Form-encoded login: a wrong password is a typed 401, a right one a token.
	_, err = anon.Login(ctx, petclient.LoginParams{Body: petclient.LoginBody{Username: "ann", Password: "nope"}})
	wantAPIError(t, err, 401, "bad_login")
	login, err := anon.Login(ctx, petclient.LoginParams{Body: petclient.LoginBody{Username: "ann", Password: "hunter2"}})
	must(t, err)

	c := petclient.New(srv.URL, petclient.WithRequestEditor(func(r *http.Request) error {
		r.Header.Set("Authorization", "Bearer "+login.Token)
		return nil
	}))

	// JSON body in, 201 with the full model out: embedded fields, time,
	// enums, MarshalText, ",string" and swaggertype fields all decode.
	rex, err := c.CreatePet(ctx, petclient.CreatePetParams{Body: petclient.NewPet{Name: "Rex", Species: petclient.SpeciesDog, Tags: []string{"good", "big"}}})
	must(t, err)
	if rex.ID != 1 || rex.Status != petclient.StatusAvailable || rex.Chip != "deadbeef" || *rex.Score != "7" ||
		*rex.Born != "2024-05-06" || rex.CreatedAt.Year() != 2026 || rex.Owner != nil {
		t.Fatalf("created pet: %+v", rex)
	}
	_, err = c.CreatePet(ctx, petclient.CreatePetParams{Body: petclient.NewPet{Species: petclient.SpeciesCat, Name: "Tom"}})
	must(t, err)
	_, err = c.CreatePet(ctx, petclient.CreatePetParams{})
	wantAPIError(t, err, 400, "bad_body")

	// Query enum, repeated query array, bounded int and header parameters.
	species, limit, reqID := petclient.SpeciesDog, 10, "req-1"
	list, err := c.ListPets(ctx, petclient.ListPetsParams{Species: &species, Tag: []string{"good", "big"}, Limit: &limit, XRequestID: &reqID})
	must(t, err)
	if list.Total != 1 || list.Items[0].Name != "Rex" {
		t.Fatalf("filtered list: %+v", list)
	}

	got, err := c.GetPet(ctx, petclient.GetPetParams{ID: rex.ID})
	must(t, err)
	if got.Name != "Rex" {
		t.Fatalf("get: %+v", got)
	}

	// Two success codes with different types.
	res, err := c.ReplacePet(ctx, petclient.ReplacePetParams{ID: rex.ID, Body: petclient.NewPet{Name: "Max", Species: petclient.SpeciesDog}})
	must(t, err)
	if res.StatusCode != 200 || res.Status200 == nil || strings.Join(res.Status200.Changed, ",") != "name" || res.Status201 != nil {
		t.Fatalf("replace existing: %+v", res)
	}
	res, err = c.ReplacePet(ctx, petclient.ReplacePetParams{ID: 99, Body: petclient.NewPet{Name: "New", Species: petclient.SpeciesBird}})
	must(t, err)
	if res.StatusCode != 201 || res.Status201 == nil || res.Status201.Species != petclient.SpeciesBird {
		t.Fatalf("replace missing: %+v", res)
	}

	// Multipart upload with a file, then a binary download.
	must(t, c.UploadPhoto(ctx, petclient.UploadPhotoParams{ID: rex.ID, Body: petclient.UploadPhotoBody{Photo: []byte("PNG"), Caption: petclient.Ptr("!")}}))
	photo, err := c.GetPhoto(ctx, petclient.GetPhotoParams{ID: rex.ID})
	must(t, err)
	if string(photo) != "PNG!" {
		t.Fatalf("photo: %q", photo)
	}

	// One status code, two media types: the client asks for JSON.
	card, err := c.GetCard(ctx, petclient.GetCardParams{ID: rex.ID})
	must(t, err)
	if card.Title != "Max" {
		t.Fatalf("card: %+v", card)
	}

	// 204 with @ID, then the typed 404.
	must(t, c.RemovePet(ctx, petclient.RemovePetParams{ID: rex.ID}))
	_, err = c.GetPet(ctx, petclient.GetPetParams{ID: rex.ID})
	wantAPIError(t, err, 404, "not_found")

	// The docs handler serves the generated files.
	spec, err := os.ReadFile("../api/docs/openapi.json")
	must(t, err)
	body, resp := get(t, srv.URL+"/docs/openapi.json", "")
	if !bytes.Equal(body, spec) || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("openapi.json differs from the file on disk (%s)", resp.Header.Get("Content-Type"))
	}
	// gen -swagger2 serves the Swagger 2.0 form too, also at doc.json,
	// where swaggo/http-swagger served it.
	v2, err := os.ReadFile("../api/docs/swagger.json")
	must(t, err)
	for _, name := range []string{"swagger.json", "doc.json"} {
		if body, resp := get(t, srv.URL+"/docs/"+name, ""); !bytes.Equal(body, v2) || resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s differs from swagger.json on disk (%s)", name, resp.Header.Get("Content-Type"))
		}
	}
	page, resp := get(t, srv.URL+"/docs/", "")
	for _, id := range []string{"Login", "ListPets", "CreatePet", "GetPet", "ReplacePet", "removePet", "UploadPhoto", "GetPhoto", "GetCard"} {
		if !bytes.Contains(page, []byte(`id="op-`+id+`"`)) {
			t.Errorf("index.html has no anchor for %s", id)
		}
	}
	if bytes.Contains(page, []byte("op-Stats")) {
		t.Error("index.html documents the excluded internal operation")
	}
	if _, r := get(t, srv.URL+"/docs/", resp.Header.Get("ETag")); r.StatusCode != http.StatusNotModified {
		t.Errorf("If-None-Match: status %d, want 304", r.StatusCode)
	}
	if _, r := get(t, srv.URL+"/docs", ""); r.Request.URL.Path != "/docs/" {
		t.Errorf("/docs did not redirect to /docs/ (ended at %s)", r.Request.URL.Path)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantAPIError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var apiErr *petclient.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("got %v, want *APIError %d", err, status)
	}
	decoded, ok := apiErr.Decoded.(*petclient.Error)
	if apiErr.StatusCode != status || !ok || decoded.Code != code {
		t.Fatalf("got %d %#v, want %d %s", apiErr.StatusCode, apiErr.Decoded, status, code)
	}
}

func get(t *testing.T, url, etag string) ([]byte, *http.Response) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	must(t, err)
	return b, resp
}

// TestDocsHandlerMounts checks the generated handler under each common mount:
// index and files are served, unknown names are 404 rather than redirects
// (no open redirect through "/\host"), the mount point without a slash
// redirects inside the mount, and If-None-Match follows RFC 9110.
func TestDocsHandlerMounts(t *testing.T) {
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(url, inm string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		resp, err := noRedirect.Do(req)
		must(t, err)
		resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Location")
	}
	mounts := map[string]func(*http.ServeMux){
		"StripPrefix(/docs) on /docs/":  func(m *http.ServeMux) { m.Handle("/docs/", http.StripPrefix("/docs", docs.Handler())) },
		"StripPrefix(/docs/) on /docs/": func(m *http.ServeMux) { m.Handle("/docs/", http.StripPrefix("/docs/", docs.Handler())) },
		"no stripping on /docs/":        func(m *http.ServeMux) { m.Handle("/docs/", docs.Handler()) },
	}
	for name, mount := range mounts {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mount(mux)
			srv := httptest.NewServer(mux)
			defer srv.Close()
			for path, want := range map[string]int{
				"/docs/": 200, "/docs/openapi.json": 200, "/docs/app.js": 200, "/docs/nope.txt": 404,
			} {
				if got, loc := do(srv.URL+path, ""); got != want {
					t.Errorf("GET %s: %d (Location %q), want %d", path, got, loc, want)
				}
			}
			// A name without a dot may be the mount point (chi's Mount does
			// not strip it), so it redirects, but only inside the mount: no
			// open redirect through "/\host".
			for _, path := range []string{"/docs/x", "/docs/%5C16909060", "/docs/%5Cevil"} {
				if got, loc := do(srv.URL+path, ""); got != http.StatusMovedPermanently || loc != path+"/" {
					t.Errorf("GET %s: %d Location %q, want 301 %s/", path, got, loc, path)
				}
			}
		})
	}

	// The mount point itself, with StripPrefix and an exact pattern.
	mux := http.NewServeMux()
	mux.Handle("/docs", http.StripPrefix("/docs", docs.Handler()))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if code, loc := do(srv.URL+"/docs?x=1", ""); code != http.StatusMovedPermanently || loc != "/docs/?x=1" {
		t.Errorf("GET /docs: %d Location %q, want 301 /docs/?x=1", code, loc)
	}

	h := httptest.NewServer(docs.Handler())
	defer h.Close()
	_, resp := get(t, h.URL+"/", "")
	etag := resp.Header.Get("ETag")
	for inm, want := range map[string]int{"*": 304, etag: 304, `"other", ` + etag: 304, "W/" + etag: 304, `"other"`: 200, `"x` + etag[1:]: 200} {
		if code, _ := do(h.URL+"/", inm); code != want {
			t.Errorf("If-None-Match %s: %d, want %d", inm, code, want)
		}
	}
}
