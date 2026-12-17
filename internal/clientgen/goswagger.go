package clientgen

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/novelai/unswag/internal/oas"
)

// The go-swagger compatibility mode (Options.GoSwagger) makes the client send
// the bytes a go-swagger v0.33.1 client on go-openapi/runtime v0.28 sends for
// the same Swagger 2.0 document, and read responses as leniently:
//
//   - struct fields are pointers and have omitempty where go-swagger's do
//     (x-unswag-goswagger, which the Swagger 2.0 conversion writes), so an
//     unset field is sent as null, left out, or as its zero value as before;
//   - fields are sorted by x-order and then by JSON name, as go-swagger sorts
//     properties, so JSON objects have the same key order;
//   - bodies are written by a json.Encoder that does not escape <, > and &
//     and ends with a newline, as go-openapi's JSON producer writes them;
//   - Accept is the operation's produces list, one header value per media
//     type, on every operation (x-unswag-produces);
//   - an empty 2xx body decodes as the zero value, as go-openapi ignores
//     io.EOF; an error body decodes its first JSON value, and an empty or
//     null one decodes as the zero value;
//   - an error body that does not decode into the type documented for its
//     status is returned as the decoding error, not as an *APIError, as
//     go-swagger returns it in place of its typed error.

// goswaggerLayout applies go-swagger's field rendering to the fields of si.
func goswaggerLayout(si *structInfo) {
	for i := range si.fields {
		fi := &si.fields[i]
		gs := fi.schema.GoSwagger
		if gs == nil {
			continue
		}
		base := strings.TrimPrefix(fi.goType, "*")
		ptr := gs.PointerOptional
		if fi.required {
			ptr = gs.PointerRequired
		}
		switch {
		case nilable(base):
			fi.goType = base // slices, maps and json.RawMessage are never pointers
		case ptr:
			fi.goType = "*" + base
		default:
			fi.goType = base
		}
		fi.omitEmpty = !fi.required && gs.OmitEmpty
	}
	slices.SortStableFunc(si.fields, func(a, b fieldInfo) int {
		ao, bo := goswaggerOrder(a.schema), goswaggerOrder(b.schema)
		switch {
		case ao != nil && bo != nil:
			if c := cmp.Compare(*ao, *bo); c != 0 {
				return c
			}
		case ao != nil:
			return -1
		case bo != nil:
			return 1
		}
		return cmp.Compare(a.json, b.json)
	})
}

func goswaggerOrder(s *oas.Schema) *float64 {
	if s.GoSwagger == nil {
		return nil
	}
	return s.GoSwagger.Order
}

// goswaggerHelpers replaces runtime helpers of client.go with their
// go-swagger compatible forms.
var goswaggerHelpers = [][2]string{
	{`func decodeJSON(r io.Reader, v any) error {
	if err := json.NewDecoder(r).Decode(v); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}`, `// decodeJSON decodes a success body. An empty body leaves v at its zero
// value, as go-openapi's runtime ignores io.EOF.
func decodeJSON(r io.Reader, v any) error {
	if err := json.NewDecoder(r).Decode(v); err != nil && err != io.EOF {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}`},
	{`func decodeAs[T any](body []byte) any {
	if string(bytes.TrimSpace(body)) == "null" {
		return nil // a nullable error body that is null
	}
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		return nil
	}
	return &v
}`, `// decodeAs decodes an error body's first JSON value, as go-openapi's
// runtime does: bytes after it are ignored, and an empty or null body is the
// zero value. A body that does not decode is a decodeFailure.
func decodeAs[T any](body []byte) any {
	var v T
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&v); err != nil && err != io.EOF {
		return decodeFailure{err}
	}
	return &v
}

// decodeFailure is an error body that does not decode into the type
// documented for its status.
type decodeFailure struct{ err error }`},
	{`func newAPIError(resp *http.Response, operation string, decode func(int, []byte) any) error {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	e := &APIError{Operation: operation, StatusCode: resp.StatusCode, Header: resp.Header, Body: body}
	if decode != nil {
		e.Decoded = decode(resp.StatusCode, body)
	}
	return e
}`, `// newAPIError returns the error for a status the operation does not
// document as successful. When the status documents a body type and the
// body does not decode into it, the error is the decoding error, not an
// *APIError, as a go-swagger client returns it.
func newAPIError(resp *http.Response, operation string, decode func(int, []byte) any) error {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	e := &APIError{Operation: operation, StatusCode: resp.StatusCode, Header: resp.Header, Body: body}
	if decode != nil {
		e.Decoded = decode(resp.StatusCode, body)
	}
	if f, ok := e.Decoded.(decodeFailure); ok {
		return fmt.Errorf("%s: decoding the %d response: %w", operation, resp.StatusCode, f.err)
	}
	return e
}`},
	{`func jsonBody(v any) (io.Reader, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(b), nil
}`, `// jsonBody writes v as go-openapi's JSON producer does: <, > and & are not
// escaped, and the body ends with a newline.
func jsonBody(v any) (io.Reader, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return &b, nil
}`},
}

func goswaggerRuntime(src []byte) ([]byte, error) {
	for _, r := range goswaggerHelpers {
		if n := bytes.Count(src, []byte(r[0])); n != 1 {
			return nil, fmt.Errorf("go-swagger compatibility: client.go has %d copies of a helper to replace", n)
		}
		src = bytes.Replace(src, []byte(r[0]), []byte(r[1]), 1)
	}
	return src, nil
}
