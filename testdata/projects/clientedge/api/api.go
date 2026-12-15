// Package api exercises client generation edge cases: cookies, array
// parameter styles, optional zero values, absent optional files, a
// "default" success response (JSON and binary), and a required recursive
// struct.
package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//	@title		Client edge cases
//	@version	1

// Node is a linked list. Next is required, so the client breaks the cycle
// of struct values with a pointer.
type Node struct {
	Value int   `json:"value" validate:"required"`
	Next  *Node `json:"next,omitempty" validate:"required"`
}

// Settings has optional fields whose zero values must reach the server.
type Settings struct {
	Enabled *bool `json:"enabled,omitempty" default:"true"`
	Limit   *int  `json:"limit,omitempty" default:"10"`
}

// Times are sent as RFC 3339 in X-When.
var _ = time.RFC3339

// Echo reports what the server received.
type Echo struct {
	Values map[string]string `json:"values" validate:"required"`
	// Note has no omitempty, so encoding/json always writes it, but Echo is
	// also a request body (POST /either), so it stays optional.
	Note string `json:"note"`
}

func echo(w http.ResponseWriter, values map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Echo{Values: values})
}

// Handler returns the API.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /settings", PutSettings)
	mux.HandleFunc("GET /items/{ids}", GetItems)
	mux.HandleFunc("POST /upload", Upload)
	mux.HandleFunc("GET /list", GetList)
	mux.HandleFunc("GET /status", GetStatus)
	mux.HandleFunc("GET /file", GetFile)
	mux.HandleFunc("GET /mixed", GetMixed)
	mux.HandleFunc("GET /any", GetAny)
	mux.HandleFunc("GET /later", GetLater)
	mux.HandleFunc("GET /text", GetText)
	mux.HandleFunc("POST /either", PostEither)
	return mux
}

// PutSettings godoc
//
//	@Accept		json
//	@Param		settings	body		Settings	true	"Settings"
//	@Success	200			{object}	Echo
//	@Router		/settings [put]
func PutSettings(w http.ResponseWriter, r *http.Request) {
	var s Settings
	_ = json.NewDecoder(r.Body).Decode(&s)
	v := map[string]string{"enabled": "absent", "limit": "absent"}
	if s.Enabled != nil {
		v["enabled"] = map[bool]string{true: "true", false: "false"}[*s.Enabled]
	}
	if s.Limit != nil {
		v["limit"] = strings.Repeat("|", *s.Limit)
	}
	echo(w, v)
}

// GetItems godoc
//
//	@Param		ids		path		[]string		true	"IDs"
//	@Param		X-Tags	header		[]string		false	"Tags"
//	@Param		pref	cookie		string			false	"Preference"
//	@Param		blob	query		[]byte			false	"Blob"
//	@Param		csv		query		[]string		false	"Comma-separated"	collectionFormat(csv)
//	@Param		X-When	header		[]*time.Time	false	"Times"
//	@Success	200		{object}	Echo
//	@Router		/items/{ids} [get]
func GetItems(w http.ResponseWriter, r *http.Request) {
	v := map[string]string{
		"ids":          strings.TrimPrefix(r.URL.EscapedPath(), "/items/"),
		"csv":          strings.Join(r.URL.Query()["csv"], "|"),
		"when":         r.Header.Get("X-When"),
		"tags":         strings.Join(r.Header.Values("X-Tags"), "|"),
		"cookieHeader": strings.Join(r.Header.Values("Cookie"), "|"),
		"blobPresent":  map[bool]string{true: "yes", false: "no"}[r.URL.Query().Has("blob")],
	}
	if c, err := r.Cookie("pref"); err == nil {
		v["pref"] = c.Value
	}
	echo(w, v)
}

// Upload godoc
//
//	@Accept		mpfd
//	@Param		note	formData	string		true	"Note"
//	@Param		file	formData	file		false	"Optional file"
//	@Param		blob	formData	[]byte		false	"Base64 text, not a file"
//	@Param		tags	formData	[]string	false	"One comma-separated field"	collectionFormat(csv)
//	@Success	200		{object}	Echo
//	@Router		/upload [post]
func Upload(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseMultipartForm(1 << 20)
	v := map[string]string{"note": r.FormValue("note"), "file": "absent", "blob": r.FormValue("blob"), "tags": strings.Join(r.MultipartForm.Value["tags"], "|")}
	if f, _, err := r.FormFile("file"); err == nil {
		b, _ := io.ReadAll(f)
		v["file"] = string(b)
	}
	echo(w, v)
}

// GetList godoc
//
//	@Success	default	{object}	Node	"A two-node list, with any 2xx status"
//	@Router		/list [get]
func GetList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNonAuthoritativeInfo)
	_ = json.NewEncoder(w).Encode(Node{Value: 1, Next: &Node{Value: 2}})
}

// GetStatus godoc
//
//	@Param		code	query		int		true	"Status to answer with"
//	@Failure	default	{object}	Echo	"Every response is an error description"
//	@Router		/status [get]
func GetStatus(w http.ResponseWriter, r *http.Request) {
	code, _ := strconv.Atoi(r.URL.Query().Get("code"))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(Echo{Values: map[string]string{"code": r.URL.Query().Get("code")}})
}

// GetFile godoc
//
//	@Produce	octet-stream
//	@Success	default	{file}	file	"The bytes, with any 2xx status"
//	@Router		/file [get]
func GetFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusNonAuthoritativeInfo)
	_, _ = w.Write([]byte("bytes"))
}

// GetMixed godoc
//
//	@Param		node	query	bool	false	"Answer with a node"
//	@Success	204
//	@Success	default	{object}	Node	"A node, with any other 2xx status"
//	@Router		/mixed [get]
func GetMixed(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("node") != "true" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Node{Value: 5})
}

// GetAny godoc
//
//	@Success	200	{object}	map[string]interface{}
//	@Router		/any [get]
func GetAny(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"a":1}`))
}

// GetLater godoc
//
//	@Success	200		{object}	Echo
//	@Success	default	"Accepted, with no body"
//	@Router		/later [get]
func GetLater(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusAccepted)
}

// GetText godoc
//
//	@Produce	plain
//	@Param		fail	query		bool	false	"Answer with an error"
//	@Success	200		{string}	string
//	@Failure	400		{object}	Echo	"A JSON error, even on a text endpoint"
//	@Router		/text [get]
func GetText(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("fail") == "true" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(Echo{Values: map[string]string{"error": "bad"}})
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("text"))
}

// PostEither godoc
//
//	@Accept		json,x-www-form-urlencoded
//	@Param		body	body		Echo	true	"Sent as JSON, which the client prefers"
//	@Success	200		{object}	Echo
//	@Router		/either [post]
func PostEither(w http.ResponseWriter, r *http.Request) {
	var e Echo
	_ = json.NewDecoder(r.Body).Decode(&e)
	echo(w, e.Values)
}
