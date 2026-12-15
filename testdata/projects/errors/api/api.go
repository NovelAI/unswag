// Package api has one mistake per diagnostic slopapi reports.
package api

import "net/http"

//	@title						Errors
//	@version					1
//	@securityDefinitions.apikey	Key
//	@in							header
//	@name						Authorization

//	@securityDefinitions.apikey	Key
//	@in							header
//	@name						X-Again

//	@securityDefinitions.apikey	Has Space
//	@in							header
//	@name						X-Space

//	@tag.name	pets
//	@tag.name	pets

//	@schemes	https,gopher
//	@schemes	http
//	@in			header
//	@Accepts	json

//	@securityDefinitions.apikey	Typo
//	@in							headers
//	@name						X-Key

//	@lisence.name	MIT
//	@hostname		example.com

// @someone wrote this comment; it is not an annotation.

//	@security	Nope

// Page is generic, which slopapi does not support yet.
type Page[T any] struct {
	Items []T `json:"items"`
}

type a struct{}
type b struct{}

// Typo godoc
//
//	@Sumary		Typo in a key
//	@Success	200
//	@Router		/typo [get]
func Typo(w http.ResponseWriter, r *http.Request) {}

// Alias godoc
//
//	@Produces	application/json
//	@Success	200
//	@Router		/alias [get]
func Alias(w http.ResponseWriter, r *http.Request) {}

// Unresolved godoc
//
//	@Success	200	{object}	nope.Thing
//	@Router		/unresolved [get]
func Unresolved(w http.ResponseWriter, r *http.Request) {}

// Generic godoc
//
//	@Success	200	{object}	Page[int]
//	@Router		/generic [get]
func Generic(w http.ResponseWriter, r *http.Request) {}

// Get godoc
//
//	@Success	200
//	@Router		/a [get]
func (a) Get(w http.ResponseWriter, r *http.Request) {}

// Get godoc
//
//	@Success	200
//	@Router		/b [get]
func (b) Get(w http.ResponseWriter, r *http.Request) {}

// MissingPathParam godoc
//
//	@Param		id	query	string	true	"ID"
//	@Success	200
//	@Router		/items/{id} [get]
func MissingPathParam(w http.ResponseWriter, r *http.Request) {}

// Detached godoc
//
//	@Success	200
//	@Router		/detached [get]

func Detached(w http.ResponseWriter, r *http.Request) {}

// DupRoute godoc
//
//	@Success	200
//	@Router		/alias [get]
func DupRoute(w http.ResponseWriter, r *http.Request) {}

// UnknownScheme godoc
//
//	@Security	Nope
//	@Success	200
//	@Router		/secure [get]
func UnknownScheme(w http.ResponseWriter, r *http.Request) {}

// TwiceSameCode godoc
//
//	@Failure	401	{object}	string	"Bad Request"
//	@Failure	401	{object}	string	"Unauthorized"
//	@Router		/twice [get]
func TwiceSameCode(w http.ResponseWriter, r *http.Request) {}

// BadParam godoc
//
//	@Param		id	somewhere	string	true	"ID"
//	@Success	600
//	@Router		/bad [get]
func BadParam(w http.ResponseWriter, r *http.Request) {}

// Spaced has a schema name with a space.
//
//	@name	Spaced Name
type Spaced struct {
	A int `json:"a"`
}

// Repeats godoc
//
//	@Summary	First
//	@Summary	Second
//	@Success	200	{string}	Spaced	"A type after a primitive kind"
//	@Header		200	{string}	X-Rate	"rate"	trailing
//	@Router		/repeats [post]
func Repeats(w http.ResponseWriter, r *http.Request) {}

// FileAsJSON godoc
//
//	@Produce	json
//	@Success	200	{file}	file
//	@Router		/file-json [get]
func FileAsJSON(w http.ResponseWriter, r *http.Request) {}

// BadName godoc
//
//	@Success	200	{object}	Spaced
//	@Router		/bad-name [get]
func BadName(w http.ResponseWriter, r *http.Request) {}

// DuplicateParams godoc
//
//	@Param		limit	query		int		false	"Limit"
//	@Param		limit	query		string	false	"Limit again"
//	@Param		f		formData	string	true	"Field"
//	@Param		f		formData	string	true	"Field again"
//	@Success	204
//	@Router		/dups [post]
func DuplicateParams(w http.ResponseWriter, r *http.Request) {}

// Wrapped embeds a generic type, which slopapi does not support yet.
type Wrapped struct {
	Page[int]
}

// Malformed godoc
//
//	@Success	0200	{integer}	file
//	@Router		relative [get]
func Malformed(w http.ResponseWriter, r *http.Request) {}

// GenericEmbed godoc
//
//	@Success	200	{object}	Wrapped
//	@Router		/wrapped [get]
func GenericEmbed(w http.ResponseWriter, r *http.Request) {}

// IntFile godoc
//
//	@Success	200	{integer}	file
//	@Router		/int-file [get]
func IntFile(w http.ResponseWriter, r *http.Request) {}

// Filter is a struct, which cannot be one query parameter.
type Filter struct {
	Q string `json:"q"`
}

// Misspelt godoc
//
//	@Success	200
//	@Routre		/misspelt [get]
func Misspelt(w http.ResponseWriter, r *http.Request) {}

// StructParams godoc
//
//	@Param		filter	query	Filter				false	"Filter"
//	@Param		multi	query	map[string][]string	false	"Map of arrays"
//	@Success	204
//	@Router		/struct-params [get]
func StructParams(w http.ResponseWriter, r *http.Request) {}

// MediaTypes godoc
//
//	@Accept		jsno
//	@Success	204
//	@Router		/media-types [post]
func MediaTypes(w http.ResponseWriter, r *http.Request) {}

// Bodies godoc
//
//	@Accept		x-www-form-urlencoded
//	@Param		filter	formData	Filter	false	"Filter"
//	@Success	204
//	@Router		/bodies [post]
func Bodies(w http.ResponseWriter, r *http.Request) {}

// TextBody godoc
//
//	@Accept		plain
//	@Param		body	body	Filter	true	"Not text"
//	@Success	204
//	@Router		/text-body [post]
func TextBody(w http.ResponseWriter, r *http.Request) {}

// Formats godoc
//
//	@Param		b	query	[]string	false	"b"	collectionFormat(ssv)
//	@Param		c	query	[]string	false	"c"	Enums(x)
//	@Success	204
//	@Router		/formats [get]
func Formats(w http.ResponseWriter, r *http.Request) {}

// ScalarFormat godoc
//
//	@Param		a	query		string	false	"a"	collectionFormat(csv)
//	@Success	200	{object}	CaseKeys
//	@Router		/scalar-format [get]
func ScalarFormat(w http.ResponseWriter, r *http.Request) {}

// CaseKeys writes a key in the wrong case.
//
//	@Name	Other
type CaseKeys struct {
	A string `json:"a"`
}

// Quoted has a json tag name with a quote.
type Quoted struct {
	Quote string `json:"it's"`
}

// NegLength has a negative length rule.
type NegLength struct {
	Neg string `json:"neg" validate:"min=-1"`
}

// EmbedMap embeds a map with json:",embed".
type EmbedMap struct {
	Map map[string]int `json:",embed"`
}

// Fields godoc
//
//	@Success	200	{object}	Quoted
//	@Success	201	{object}	NegLength
//	@Success	202	{object}	EmbedMap
//	@Router		/fields [get]
func Fields(w http.ResponseWriter, r *http.Request) {}

// FormBody godoc
//
//	@Accept		x-www-form-urlencoded
//	@Param		body	body	string	true	"Not a struct"
//	@Success	204
//	@Router		/form-body [post]
func FormBody(w http.ResponseWriter, r *http.Request) {}

// FormFormat godoc
//
//	@Param		tags	formData	[]string	false	"Tags"	collectionFormat(csv)
//	@Param		q		query		string		false	"q"		minlength(-1)
//	@Success	204
//	@Router		/form-format [post]
func FormFormat(w http.ResponseWriter, r *http.Request) {}

// OddHeader godoc
//
//	@Header		200	{{string}}	X-Odd
//	@Success	200
//	@Router		/odd-header [get]
func OddHeader(w http.ResponseWriter, r *http.Request) {}

// NoContent godoc
//
//	@Success	204	{string}	string	"done"
//	@Router		/no-content [post]
func NoContent(w http.ResponseWriter, r *http.Request) {}
