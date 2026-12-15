// Package apidocs serves the documentation of an OpenAPI 3.1 document
// written by unswag gen: an HTML page rendered from the document, the
// document itself as openapi.json, and the page's script and stylesheet.
//
// The page is rendered once, when New is called, and is complete without
// JavaScript, so a client that only fetches HTML reads every operation and
// schema. The script adds collapsing, schema trees, examples, an Authorize
// dialog and Try it out.
//
// unswag gen writes a docs.go that embeds openapi.json and calls New, so
// only openapi.json and that file are committed. With gen -swagger2, docs.go
// also embeds swagger.json and passes it with WithSwagger2.
package apidocs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/novelai/unswag/internal/oas"
	"github.com/novelai/unswag/internal/render"
)

// Option configures New.
type Option func(*options)

type options struct {
	swagger2 []byte
}

// WithSwagger2 also serves spec, the Swagger 2.0 form of the document, as
// swagger.json and as doc.json, the path where swaggo/http-swagger served
// its document, so that clients generated from that URL keep working.
func WithSwagger2(spec []byte) Option {
	return func(o *options) { o.swagger2 = spec }
}

type file struct {
	body  []byte
	etag  string
	ctype string
}

// New returns a handler for the documentation of spec, an OpenAPI 3.1
// document in JSON. It works with or without prefix stripping:
//
//	mux.Handle("/docs/", http.StripPrefix("/docs", h))
//	r.Mount("/docs", h) // chi
//
// A path ending in "/" serves the page, and openapi.json, app.js and
// style.css are served by their file name, as are swagger.json and doc.json
// with WithSwagger2. When StripPrefix leaves an empty
// path (a request for "/docs" with StripPrefix("/docs")), or the last
// element has no dot and names no file (chi's Mount passes "/docs"), the
// handler redirects to the original request path plus "/", so that the
// page's relative links resolve. Anything else is 404. Responses carry an
// ETag, and a matching If-None-Match is answered with 304.
func New(spec []byte, opts ...Option) (http.Handler, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	doc, err := oas.Decode(spec)
	if err != nil {
		return nil, fmt.Errorf("apidocs: reading the OpenAPI document: %w", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1.") {
		return nil, fmt.Errorf("apidocs: want an OpenAPI 3.1 document, got version %q", doc.OpenAPI)
	}
	byName := map[string]file{}
	add := func(name, ctype string, body []byte) {
		sum := sha256.Sum256(body)
		byName[name] = file{body, `"` + hex.EncodeToString(sum[:12]) + `"`, ctype}
	}
	add("index.html", "text/html; charset=utf-8", render.Page(doc))
	add("openapi.json", "application/json", spec)
	add("app.js", "text/javascript; charset=utf-8", render.AppJS)
	add("style.css", "text/css; charset=utf-8", render.StyleCSS)
	if o.swagger2 != nil {
		var v2 struct {
			Swagger string `json:"swagger"`
		}
		if err := json.Unmarshal(o.swagger2, &v2); err != nil || v2.Swagger != "2.0" {
			return nil, fmt.Errorf("apidocs: WithSwagger2 wants a Swagger 2.0 document (\"swagger\": \"2.0\")")
		}
		add("swagger.json", "application/json", o.swagger2)
		add("doc.json", "application/json", o.swagger2)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := "index.html"
		switch p := r.URL.Path; {
		case p == "":
			if loc, ok := withSlash(r.RequestURI); ok {
				http.Redirect(w, r, loc, http.StatusMovedPermanently)
				return
			}
		case strings.HasSuffix(p, "/"):
		default:
			name = path.Base(p)
			if _, ok := byName[name]; !ok {
				// The mount point without a slash when the router does not
				// strip it (chi's Mount): redirect to the original path
				// plus "/", which stays inside the mount.
				if !strings.Contains(name, ".") {
					if loc, ok := withSlash(r.RequestURI); ok {
						http.Redirect(w, r, loc, http.StatusMovedPermanently)
						return
					}
				}
				http.NotFound(w, r)
				return
			}
		}
		f := byName[name]
		h := w.Header()
		h.Set("Content-Type", f.ctype)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("ETag", f.etag)
		h.Set("Cache-Control", "no-cache")
		if name == "index.html" {
			h.Set("Link", `<openapi.json>; rel="alternate"; type="application/openapi+json"`)
		}
		if etagMatches(r.Header.Get("If-None-Match"), f.etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(f.body)
	}), nil
}

// withSlash returns the path of the original request URI with a trailing
// slash, and false when it already has one or is not a plain local path.
// Using the original path keeps the redirect inside the mount, and refusing
// "//" and "/\" prefixes keeps it on this host.
func withSlash(requestURI string) (string, bool) {
	u, err := url.ParseRequestURI(requestURI)
	if err != nil || u.Host != "" {
		return "", false
	}
	p := u.EscapedPath()
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") || strings.HasSuffix(p, "/") {
		return "", false
	}
	if u.RawQuery != "" {
		return p + "/?" + u.RawQuery, true
	}
	return p + "/", true
}

// etagMatches implements If-None-Match: a list of entity tags, or "*".
func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimSpace(t)
		if t == "*" || strings.TrimPrefix(t, "W/") == etag {
			return true
		}
	}
	return false
}
