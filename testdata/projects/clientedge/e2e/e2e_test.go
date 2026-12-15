// Package e2e calls the clientedge API through the generated client.
package e2e

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.com/clientedge/api"
	"example.com/clientedge/client/edgeclient"
)

func TestClientEdges(t *testing.T) {
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	c := edgeclient.New(srv.URL)
	ctx := t.Context()

	got := func(e *edgeclient.Echo, err error) map[string]string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return e.Values
	}

	// Optional zero values are sent; absent ones are not.
	v := got(c.PutSettings(ctx, edgeclient.PutSettingsParams{Body: edgeclient.Settings{Enabled: edgeclient.Ptr(false), Limit: edgeclient.Ptr(0)}}))
	if v["enabled"] != "false" || v["limit"] != "" {
		t.Errorf("zero values: %v", v)
	}
	v = got(c.PutSettings(ctx, edgeclient.PutSettingsParams{}))
	if v["enabled"] != "absent" || v["limit"] != "absent" {
		t.Errorf("absent values: %v", v)
	}

	// Path and header arrays use simple style; cookies are one header with
	// unescaped values; an empty optional []byte is not sent.
	v = got(c.GetItems(ctx, edgeclient.GetItemsParams{IDs: []string{"a", "b"}, XTags: []string{"x", "y"}, Pref: edgeclient.Ptr("a/b=c")}))
	if v["ids"] != "a,b" || v["tags"] != "x,y" || v["pref"] != "a/b=c" || v["blobPresent"] != "no" {
		t.Errorf("items: %v", v)
	}
	// Each path array element is escaped, so a comma inside one is not a
	// separator; collectionFormat(csv) sends one comma-separated query
	// value; pointer elements are formatted as their values (RFC 3339).
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	v = got(c.GetItems(ctx, edgeclient.GetItemsParams{IDs: []string{"a,b", "c"}, Csv: []string{"x", "y"}, XWhen: []*time.Time{&when}}))
	if v["ids"] != "a%2Cb,c" || v["csv"] != "x,y" || v["when"] != "2026-01-02T03:04:05Z" {
		t.Errorf("items with escaping: %v", v)
	}
	v = got(c.GetItems(ctx, edgeclient.GetItemsParams{IDs: []string{"z"}, Blob: []byte("hi")}))
	if v["blobPresent"] != "yes" || v["cookieHeader"] != "" {
		t.Errorf("items with blob: %v", v)
	}

	// An optional file left nil is not sent as an empty part.
	v = got(c.Upload(ctx, edgeclient.UploadParams{Body: edgeclient.UploadBody{Note: "n"}}))
	if v["file"] != "absent" || v["note"] != "n" {
		t.Errorf("upload without file: %v", v)
	}
	// A file is a file part; []byte is base64 text; a csv array is one field.
	v = got(c.Upload(ctx, edgeclient.UploadParams{Body: edgeclient.UploadBody{Note: "n", File: []byte("data"), Blob: []byte("hi"), Tags: []string{"a", "b"}}}))
	if v["file"] != "data" || v["blob"] != "aGk=" || v["tags"] != "a,b" {
		t.Errorf("upload with file: %v", v)
	}

	// A cookie value with a byte a cookie cannot carry is an error, not a
	// silently changed value.
	if _, err := c.GetItems(ctx, edgeclient.GetItemsParams{IDs: []string{"a"}, Pref: edgeclient.Ptr("café;x")}); err == nil || !strings.Contains(err.Error(), "not allowed in a cookie") {
		t.Errorf("invalid cookie: %v", err)
	}

	// @Failure default: a 2xx is not decoded as success, and an error
	// status decodes into the documented type.
	if err := c.GetStatus(ctx, edgeclient.GetStatusParams{Code: 200}); err != nil {
		t.Errorf("2xx with a failure default: %v", err)
	}
	var apiErr *edgeclient.APIError
	err := c.GetStatus(ctx, edgeclient.GetStatusParams{Code: 500})
	if !errors.As(err, &apiErr) {
		t.Fatalf("500: %v", err)
	}
	if e, ok := apiErr.Decoded.(*edgeclient.Echo); !ok || e.Values["code"] != "500" {
		t.Errorf("500 decoded as %#v", apiErr.Decoded)
	}

	// A "default" success response decodes on a 203.
	n, err := c.GetList(ctx, edgeclient.GetListParams{})
	if err != nil {
		t.Fatal(err)
	}
	if n.Value != 1 || n.Next == nil || n.Next.Value != 2 {
		t.Errorf("list: %+v", n)
	}

	// A binary "default" success returns the bytes.
	b, err := c.GetFile(ctx, edgeclient.GetFileParams{})
	if err != nil || string(b) != "bytes" {
		t.Errorf("file: %q, %v", b, err)
	}

	// A 204 beside a default body: the result says which one came.
	mixed, err := c.GetMixed(ctx, edgeclient.GetMixedParams{})
	if err != nil || mixed.StatusCode != 204 || mixed.Default != nil {
		t.Errorf("mixed 204: %+v, %v", mixed, err)
	}
	mixed, err = c.GetMixed(ctx, edgeclient.GetMixedParams{Node: edgeclient.Ptr(true)})
	if err != nil || mixed.StatusCode != 200 || mixed.Default == nil || mixed.Default.Value != 5 {
		t.Errorf("mixed 200: %+v, %v", mixed, err)
	}

	// map[string]interface{} is any JSON object.
	m, err := c.GetAny(ctx, edgeclient.GetAnyParams{})
	if err != nil || string(m["a"]) != "1" {
		t.Errorf("any: %v, %v", m, err)
	}

	// A bodiless default covers other 2xx statuses.
	if e, err := c.GetLater(ctx, edgeclient.GetLaterParams{}); err != nil || e != nil {
		t.Errorf("later: %v, %v", e, err)
	}

	// A text endpoint's JSON error decodes.
	if s, err := c.GetText(ctx, edgeclient.GetTextParams{}); err != nil || s == nil || *s != "text" {
		t.Errorf("text: %v, %v", s, err)
	}
	_, err = c.GetText(ctx, edgeclient.GetTextParams{Fail: edgeclient.Ptr(true)})
	if !errors.As(err, &apiErr) || apiErr.Operation != "GetText" || !strings.HasPrefix(err.Error(), "GetText: 400 ") {
		t.Fatalf("text failure: %v", err)
	}
	if e, ok := apiErr.Decoded.(*edgeclient.Echo); !ok || e.Values["error"] != "bad" {
		t.Errorf("text failure decoded as %#v", apiErr.Decoded)
	}

	// A body that offers JSON and a form is sent as JSON.
	v = got(c.PostEither(ctx, edgeclient.PostEitherParams{Body: edgeclient.Echo{Values: map[string]string{"k": "v"}}}))
	if v["k"] != "v" {
		t.Errorf("either: %v", v)
	}
}
