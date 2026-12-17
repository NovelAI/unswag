// Command driver calls every operation of testdata/compat.json through a
// go-swagger v0.33.1 client and an unswag -goswagger-compat client, against
// one recording server, and prints a DIFF line for every request whose
// bytes differ and every response the clients read differently. The parity
// test copies it next to the two generated clients and runs it.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/go-openapi/runtime"
	httptransport "github.com/go-openapi/runtime/client"
	"github.com/go-openapi/strfmt"

	gsclient "github.com/novelai/unswag/internal/goswaggerparity/gen/gs/client"
	"github.com/novelai/unswag/internal/goswaggerparity/gen/gs/client/ops"
	us "github.com/novelai/unswag/internal/goswaggerparity/gen/us"
)

// operation pairs the params types of one operation in both clients.
type operation struct {
	name     string
	gsParams func() any // a pointer to go-swagger's params struct
	usParams func() any // a pointer to unswag's params struct
	// responses the server sends for the response comparison
	responses []response
}

type response struct {
	status int
	ct     string
	body   string
}

const (
	thing   = `{"id":1,"name":"n","flag":true,"ratio":0.5,"kind":"a","child":{"x":"y","y":2},"list":["l"],"names":["m"],"meta":{"k":"v"},"ro":"r","weight":0,"tags":null,"inline":{"a":"b","deeper":{"z":true}},"unknown":1}`
	child   = `{"x":"y","y":2}`
	problem = `{"message":"m","reason":"r"}`
	html    = "<html><body>502 Bad Gateway</body></html>"
)

// errorCases are the bodies sent for a documented error status.
func errorCases(status int) []response {
	return []response{
		{status, "application/json", problem},
		{status, "application/json", problem + "xyz"}, // trailing bytes after the first value
		{status, "application/json", ""},
		{status, "application/json", "null"},
		{status, "application/json", "  \n"},
		{status, "application/json", html},    // not JSON
		{status, "application/json", `["a"]`}, // JSON of the wrong type
		{500, "application/json", problem},    // an undocumented status
		{500, "text/html", html},              // an undocumented status from a proxy
	}
}

func successCases(status int, body string) []response {
	return []response{
		{status, "application/json", body},
		{status, "application/json", ""},
		{status, "application/json", " \n "},
		{status, "application/json", body + "trailing"},
	}
}

var operations = []operation{
	{"CreateThing", func() any { return &ops.CreateThingParams{} }, func() any { return &us.CreateThingParams{} },
		append(successCases(201, thing), errorCases(400)...)},
	{"GetThing", func() any { return &ops.GetThingParams{} }, func() any { return &us.GetThingParams{} },
		append(successCases(200, thing), errorCases(404)...)},
	{"DeleteThing", func() any { return &ops.DeleteThingParams{} }, func() any { return &us.DeleteThingParams{} },
		append([]response{{204, "", ""}}, errorCases(404)...)},
	{"PatchThing", func() any { return &ops.PatchThingParams{} }, func() any { return &us.PatchThingParams{} },
		append(successCases(200, child), errorCases(400)...)},
	{"ReplaceThing", func() any { return &ops.ReplaceThingParams{} }, func() any { return &us.ReplaceThingParams{} },
		append(successCases(200, thing), append(successCases(201, child), response{500, "application/json", problem})...)},
	{"Search", func() any { return &ops.SearchParams{} }, func() any { return &us.SearchParams{} },
		successCases(200, `{"total":2,"items":[`+child+`]}`)},
}

// recorder answers with the next response and records the raw request.
type recorder struct {
	resp response
	last []byte
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s\n", r.Method, r.RequestURI)
	keys := make([]string, 0, len(r.Header))
	for k := range r.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s: %q\n", k, r.Header[k])
	}
	fmt.Fprintf(&b, "\n%s", body)
	rec.last = b.Bytes()
	if rec.resp.ct != "" {
		w.Header().Set("Content-Type", rec.resp.ct)
	}
	w.WriteHeader(rec.resp.status)
	io.WriteString(w, rec.resp.body)
}

// mode says how fill sets the leaves of a request body.
type mode string

const (
	unset mode = "unset" // nested objects allocated, leaves left at their zero value
	set   mode = "set"   // every leaf set to a non-zero value
	zero  mode = "zero"  // every pointer allocated, every leaf the zero value, collections empty
)

// strfmtFields are the corpus properties with a string format go-swagger
// types with go-openapi/strfmt. Those types marshal themselves with
// json.Marshal, which escapes <, > and & whatever the encoder says; the
// compat client does not reproduce that (a documented gap), so these fields
// get a value without those characters.
var strfmtFields = map[string]bool{"ident": true, "identDefault": true}

// fill sets v, the value of the JSON property name, according to m.
func fill(v reflect.Value, name string, m mode, depth int) {
	if depth > 16 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		elem := v.Type().Elem()
		if elem.Kind() == reflect.Struct || m != unset {
			p := reflect.New(elem)
			fill(p.Elem(), name, m, depth+1)
			v.Set(p)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if !f.IsExported() || f.Name == "Context" || f.Name == "HTTPClient" {
				continue
			}
			fname, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			fill(v.Field(i), fname, m, depth+1)
		}
	case reflect.Slice:
		elem := v.Type().Elem()
		structs := elem.Kind() == reflect.Struct || (elem.Kind() == reflect.Pointer && elem.Elem().Kind() == reflect.Struct)
		switch {
		case m == zero:
			v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		case m == set || structs:
			s := reflect.MakeSlice(v.Type(), 2, 2)
			fill(s.Index(0), name, m, depth+1)
			fill(s.Index(1), name, m, depth+1)
			v.Set(s)
		}
	case reflect.Map:
		switch m {
		case zero:
			v.Set(reflect.MakeMap(v.Type()))
		case set:
			mv := reflect.MakeMap(v.Type())
			e := reflect.New(v.Type().Elem()).Elem()
			fill(e, name, m, depth+1)
			mv.SetMapIndex(reflect.ValueOf("k").Convert(v.Type().Key()), e)
			v.Set(mv)
		}
	case reflect.String:
		switch {
		case m == set && strfmtFields[name]:
			v.SetString("v'\"é\u2028")
		case m == set:
			v.SetString("v&<x>'\"é\u2028")
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if m == set {
			v.SetInt(7)
		}
	case reflect.Float32, reflect.Float64:
		if m == set {
			v.SetFloat(1.5)
		}
	case reflect.Bool:
		if m == set {
			v.SetBool(true)
		}
	}
}

// params fills a params struct: the body with m, every other parameter set.
func params(p any, m mode) any {
	v := reflect.ValueOf(p).Elem()
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if !f.IsExported() || f.Name == "Context" || f.Name == "HTTPClient" {
			continue
		}
		t := f.Type
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() == reflect.Struct {
			fill(v.Field(i), "", m, 0) // the body
		} else {
			fill(v.Field(i), "", set, 0)
		}
	}
	return p
}

// outcome is what a client made of a response.
type outcome struct {
	Kind    string // ok, status-error, plain-error
	Status  int
	Payload string
}

func payloadJSON(v reflect.Value) string {
	for v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	if !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return ""
	}
	b, err := json.Marshal(v.Interface())
	if err != nil {
		return "marshal: " + err.Error()
	}
	return string(b)
}

func callGS(cl *gsclient.Parity, name string, p any) outcome {
	out := reflect.ValueOf(cl.Ops).MethodByName(name).Call([]reflect.Value{reflect.ValueOf(p)})
	if err, _ := out[len(out)-1].Interface().(error); err != nil {
		var apiErr *runtime.APIError
		if errors.As(err, &apiErr) {
			return outcome{Kind: "status-error", Status: apiErr.Code}
		}
		ev := reflect.ValueOf(err)
		if code := ev.MethodByName("Code"); code.IsValid() {
			o := outcome{Kind: "status-error", Status: int(code.Call(nil)[0].Int())}
			if f := ev.Elem().FieldByName("Payload"); f.IsValid() {
				o.Payload = payloadJSON(f)
			}
			return o
		}
		if os.Getenv("DEBUG") != "" {
			fmt.Println("go-swagger error:", name, err)
		}
		return outcome{Kind: "plain-error"}
	}
	for _, r := range out[:len(out)-1] {
		if r.IsNil() {
			continue
		}
		o := outcome{Kind: "ok"}
		if f := r.Elem().FieldByName("Payload"); f.IsValid() {
			o.Payload = payloadJSON(f)
		}
		return o
	}
	return outcome{Kind: "ok"}
}

func callUS(cl *us.Client, name string, p any) outcome {
	out := reflect.ValueOf(cl).MethodByName(name).Call([]reflect.Value{reflect.ValueOf(context.Background()), reflect.ValueOf(p).Elem()})
	if err, _ := out[len(out)-1].Interface().(error); err != nil {
		var apiErr *us.APIError
		if errors.As(err, &apiErr) {
			return outcome{Kind: "status-error", Status: apiErr.StatusCode, Payload: payloadJSON(reflect.ValueOf(apiErr.Decoded))}
		}
		return outcome{Kind: "plain-error"}
	}
	if len(out) == 1 {
		return outcome{Kind: "ok"}
	}
	r := out[0]
	if r.Kind() == reflect.Pointer && !r.IsNil() && r.Elem().Kind() == reflect.Struct {
		if f := r.Elem().FieldByName("StatusCode"); f.IsValid() {
			// A result struct: the payload is the one status field set.
			for i := range r.Elem().NumField() {
				if fv := r.Elem().Field(i); strings.HasPrefix(r.Elem().Type().Field(i).Name, "Status") && fv.Kind() == reflect.Pointer && !fv.IsNil() {
					return outcome{Kind: "ok", Payload: payloadJSON(fv)}
				}
			}
		}
	}
	return outcome{Kind: "ok", Payload: payloadJSON(r)}
}

func main() {
	rec := &recorder{}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	// As an application of a go-swagger client does, register the JSON
	// producer for the media type with a charset that the document
	// consumes; go-openapi only registers the bare one.
	transport := httptransport.New(host, "/v1", []string{"http"})
	transport.Producers["application/json;charset=utf-8"] = runtime.JSONProducer()
	gs := gsclient.New(transport, strfmt.Default)
	uc := us.New(srv.URL + "/v1")

	diffs, checks := 0, 0
	report := func(format string, args ...any) {
		diffs++
		fmt.Printf("DIFF "+format+"\n", args...)
	}
	for _, op := range operations {
		// Requests: the same values through both clients, in each mode.
		for _, m := range []mode{unset, set, zero} {
			rec.resp = response{status: 599}
			callGS(gs, op.name, params(op.gsParams(), m))
			gsReq := rec.last
			callUS(uc, op.name, params(op.usParams(), m))
			checks++
			if !bytes.Equal(gsReq, rec.last) {
				report("%s request (%s):\n--- go-swagger\n%s\n--- unswag\n%s", op.name, m, gsReq, rec.last)
			}
		}
		// Responses: the same response read by both clients.
		for _, r := range op.responses {
			rec.resp = r
			g := callGS(gs, op.name, params(op.gsParams(), set))
			rec.resp = r
			u := callUS(uc, op.name, params(op.usParams(), set))
			checks++
			if g != u {
				report("%s response %d %q %q:\n  go-swagger %+v\n  unswag     %+v", op.name, r.status, r.ct, r.body, g, u)
			}
		}
	}
	fmt.Printf("%d checks, %d differences\n", checks, diffs)
	if diffs > 0 {
		os.Exit(1)
	}
}
