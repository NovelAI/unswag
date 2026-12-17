# unswag

unswag reads swag-style annotation comments in Go source and produces an OpenAPI 3.1 document, static HTML documentation, and a Go client. It replaces the combination of swaggo/swag (spec generation and `swag fmt`), http-swagger (documentation UI), and go-swagger (client generation).

- `unswag gen` writes `openapi.json` and a `docs.go` file whose `Handler()` serves it with a complete server-rendered HTML page.
- `unswag fmt` aligns annotation comments with the same layout as `swag fmt`, and changes nothing else in the file.
- `unswag client` generates a Go client that depends only on the standard library.
- `unswag migrate swag` rewrites spellings that swag accepts and unswag rejects, then compares the new document with the old Swagger 2.0 one.

The module path is `github.com/novelai/unswag`. The minimum Go version is 1.27. The license is MIT.

## Performance

Measured on two production services with 34 operations and about 60 schemas each, on an Apple-silicon laptop, median of 7 warm runs, with installed binaries:

| Step | Tool | Service A | Service B |
|---|---|---|---|
| Spec | swag v1.16.6 `init --parseDependency --parseDepth 1` | 2573 ms | 1191 ms |
| Spec | `unswag gen` | 36 ms | 15 ms |
| Client | go-swagger v0.33.1 `generate client --with-flatten full` | 4484 ms | 5064 ms |
| Client | `unswag client` | 10.1 ms | 9.9 ms |

On the synthetic benchmark corpus (100 routes, 500 schemas), `unswag gen` takes about 20 ms and `unswag client` about 25 ms.

`scripts/compare.sh` runs the same comparison on another codebase. It takes the old and new commands for each step in environment variables and uses hyperfine when it is installed.

## Install

```
go install github.com/novelai/unswag/cmd/unswag@latest
```

or, to build it with the module's own toolchain on every run, as a tool dependency (Go 1.24 or newer):

```
go get -tool github.com/novelai/unswag/cmd/unswag
go tool unswag gen
```

unswag reads Go code with the standard library of the Go it was built with, and documents that version's `encoding/json` rules. `gen`, `migrate` and `fmt` stop with an error when the module's `go.mod` or `go.work` declares a newer Go version than that, or contains a directive unswag cannot parse; rebuild unswag with the newer Go. A tool dependency rebuilds it automatically.

## Generating the document and documentation

```
unswag gen -d . -o docs
```

`-d` is the module directory to scan (in a workspace, the module's directory, not the `go.work` directory) and `-o` is the output directory. The command writes these files to the output directory:

| File | Content |
|---|---|
| `openapi.json` | The OpenAPI 3.1 document. Keys are in a fixed order, so two runs on the same input produce identical bytes. |
| `docs.go` | Embeds `openapi.json` and defines `Handler()`, which serves it with the HTML page through package `github.com/novelai/unswag/apidocs`. The package name is the base name of `-o` unless `-package` sets it. |

These two files are the ones to commit. The page, `index.html`, is rendered from `openapi.json` when `Handler()` is called (about 2 ms for an API of 35 operations): every operation, parameter, request body, response, and schema, complete without JavaScript, so `curl` or an agent that fetches the URL receives the full documentation. Its stylesheet and script, `style.css` and `app.js`, are part of package `apidocs`, and no file loads anything from another host. The consuming module therefore depends on unswag at run time, through `apidocs` only, which uses only the standard library. Earlier versions of `gen` wrote `index.html`, `app.js` and `style.css` to the output directory; `gen` names them when it finds them, and they can be deleted.

Other flags:

- `-exclude-tags a,b` leaves out every operation that has one of the tags.
- `-dirs a,b` scans more directories of the module or workspace. A module that holds several APIs passes one service's directory, which has the general info, as `-d`, and the shared handler packages as `-dirs`. `gen` warns when it finds no operations.
- `-swagger2` also writes `swagger.json`, the Swagger 2.0 form of the document, for tools that read only Swagger 2.0, such as go-swagger. See Swagger 2.0 below.
- `-spec-only` writes only `openapi.json` (and `swagger.json` with `-swagger2`).
- `-timings` prints the time of each phase to stderr, and reports whether the `go list` fallback ran (see Type resolution).
- `-cpuprofile file` writes a CPU profile.

Files whose content is unchanged are not rewritten, so their modification times stay the same.

On an annotation error, `gen` prints every problem it finds, each as `file:line:column: message`, and writes nothing.

### Swagger 2.0

`swagger.json` is derived from the OpenAPI 3.1 document. It follows what swag writes where go-swagger and similar tools depend on it, so that clients generated from a swag document keep their API:

- An operation has an `operationId` only when `@ID` sets one; tools then name it after its method and path, as they do for swag documents.
- A body parameter keeps its `@Param` name, which go-swagger uses as the field name. The OpenAPI 3.1 document records it as `x-codegen-request-body-name`.
- A form body becomes `formData` parameters; a file field is `type: file`, and a `collectionFormat(csv)` array is `collectionFormat: csv`. Query arrays are `multi` unless `collectionFormat(csv)` is set; path and header arrays are `csv`.
- `servers` become `host`, `basePath` and `schemes`. A bearer scheme becomes an API key in the `Authorization` header, as swag writes it.
- A nullable value is `x-nullable: true`; a nullable reference to a component is a `$ref` with `x-nullable: true` beside it. A reference with a description, default, narrowed enum, format or bound is wrapped in `allOf`, which carries those keywords, since Swagger 2.0 ignores keywords beside `$ref`. A parameter that refers to a component takes the keywords written beside the reference. Base64 strings are `format: byte`; binary bodies are `format: binary`, and binary responses are `type: file`.
- A response whose media types have different schemas (a file or JSON, by content negotiation) keeps the JSON schema; `produces` lists every type.
- go-swagger names enum constants after the letters and digits of each value. An enum with two values that have the same letters and digits (`<` and `>`) would give constants with the same name, so it is written as `x-unswag-enum` and listed in the description instead of `enum`.

The output is more precise than swag's where swag loses information, and go-swagger types follow: a `uint64` field is `format: uint64`, a pointer field without `omitempty` is `x-nullable`, a `[]byte` field is `format: byte`, and enums from `validate:"oneof=..."` are written.

What Swagger 2.0 cannot express is an error that names the construct's JSON pointer in the OpenAPI 3.1 document, and nothing is written: cookie parameters, API keys in a cookie, query map parameters, arrays of files, a response whose media types have different schemas none of which is JSON, and several servers with different hosts or paths.

### Serving the documentation

`Handler()` serves `index.html` for any path that ends in `/`, and `openapi.json` and the assets by their file name. With `-swagger2`, `docs.go` also embeds `swagger.json`, and `Handler()` serves it as `swagger.json` and as `doc.json`, the path where swaggo/http-swagger served its document, so clients generated from that URL keep working after a migration. A path whose last element has no dot and names no file is redirected to the same path with a trailing slash, so a router that passes the mount point itself (chi's `Mount` passes `/docs`) reaches the page; any other path gets 404. It sets `ETag` and answers a matching `If-None-Match` (an entity tag, a list, or `*`) with 304. It works with or without prefix stripping:

```go
mux.Handle("/docs/", http.StripPrefix("/docs", docs.Handler()))
```

```go
r.Mount("/docs", docs.Handler()) // chi
```

When `StripPrefix` leaves an empty path (`/docs` with `StripPrefix("/docs", ...)` on an exact pattern), the handler redirects to the original request path plus `/`, so the relative links in `index.html` resolve. Links to the documentation end in `/` (`/docs/`). `apidocs.New(spec)` builds the same handler from any OpenAPI 3.1 document unswag wrote; `apidocs.WithSwagger2(v2)` adds the Swagger 2.0 form.

The page works without JavaScript. With JavaScript, `app.js` collapses operations into rows, renders expandable schema trees with generated examples, and adds an Authorize dialog (credentials are kept in the tab's sessionStorage) and Try it out. Browsers do not let a page set the `Cookie` header, so Try it out does not send cookie parameters or cookie API keys; the curl command it shows includes them.

## Formatting annotations

```
unswag fmt [-l] [-check] [path ...]
```

Without flags, `fmt` rewrites files in place. `-l` lists the files that would change. `-check` lists them and exits with status 1 if there are any, for use in CI. Paths default to the current directory; directories are walked recursively, test files included, skipping `vendor`, `testdata`, nested modules, and generated files (a `// Code generated ... DO NOT EDIT.` line before the package clause). A file that fails to parse is reported and the others are still processed.

The layout matches swag v1.16 `swag fmt`: each annotation line becomes `//\t@Key\t<body>`, fields of `@Param`, `@Success`, `@Failure`, `@Response`, and `@Header` are separated by tabs, and all annotation lines of one comment group are aligned into columns. A codebase already formatted by `swag fmt` therefore produces no diff.

`unswag fmt` differs from `swag fmt` in these ways:

- It does not run goimports. `swag fmt` runs goimports on every file it visits, which reorders imports and moves comments that have nothing to do with annotations.
- It formats only the comment groups that `unswag gen` reads: operation blocks (groups with `@Router`), the general info block (the same groups gen reads; see docs/annotations.md), and type comments with `@name` or `@Description`, including indented and trailing ones. `swag fmt` rewrites any comment line that starts with `@`, including `@param` prose in ordinary doc comments and comments inside function bodies.
- In a doc comment that mixes `/* */` and `//` comments it only aligns, as gofmt leaves such groups alone.
- For a doc comment, it applies the same reformatting that gofmt applies (`go/doc/comment`), so gofmt never changes its output.
- It leaves alone a comment line that contains a form feed or vertical tab. `text/tabwriter` treats those characters as line breaks, and `swag fmt` produces a file that does not parse.

The output satisfies two properties, which fuzz tests check: formatting twice gives the same result as formatting once, and gofmt does not change the result. A comment group for which the swag layout and gofmt's doc comment rules never agree is left unchanged, and `fmt` prints its position on stderr.

## Generating a client

```
unswag client -spec docs/openapi.json -o client/apiclient
```

The command writes `client.go`, `models.go`, and `operations.go`. The package name is the base name of `-o` unless `-package` sets it.

```go
c := apiclient.New("https://api.example.com",
	apiclient.WithHTTPClient(httpClient),
	apiclient.WithRequestEditor(func(r *http.Request) error {
		r.Header.Set("Authorization", "Bearer "+token)
		return nil
	}))

pet, err := c.GetPet(ctx, apiclient.GetPetParams{ID: 42})
var apiErr *apiclient.APIError
if errors.As(err, &apiErr) {
	// apiErr.Operation ("GetPet"), apiErr.StatusCode, apiErr.Body, and
	// apiErr.Decoded, which holds the type documented for that status, for
	// example *apiclient.Error.
}
```

Rules of the generated code:

- Each operation is one method on `Client`, named by its operationId. Each method takes a params struct and optional per-call request editors.
- Path parameters and required parameters are values. Optional parameters and optional fields are pointers (slices and maps excepted), so a zero value such as `false` can be sent and an absent value is left out; `apiclient.Ptr(v)` makes the pointer. The request body is the `Body` field of the params struct.
- Arrays in query parameters repeat the parameter; arrays in path and header parameters are comma-separated (OpenAPI simple style). Cookie parameters are sent in one `Cookie` header, unescaped; a value with a byte RFC 6265 does not allow in a cookie is an error rather than being changed.
- When an operation has one success type, the method returns it. A `default` response with that type, or a `default` response that is the only success description, also covers 2xx statuses that are not listed. A `default` written with `@Failure` (marked `x-unswag-failure`) is never decoded as success. Every `default` response decodes into `APIError.Decoded` for error statuses. When it has several (for example 200 with one type and 201 with another), the method returns a result struct with `StatusCode` and one field per status. When it has none, the method returns only an error.
- A response that is not JSON is returned as `[]byte` when it is binary (`{file}`, `image/png`) and as `*string` when it is a plain string (`text/plain`, a JWT). When one status has both a JSON and a binary media type, the client requests JSON. A 204 or 205 response is never read, even when a `default` response covers it.
- When a request body offers JSON and a form, the client sends JSON. A declared `Accept` or `Content-Type` header parameter, when set, replaces the value the client would send.
- Enum constants take the names in `x-enum-varnames`, which swag writes from the Go constants, as given; a value without one is named after the type and the value.
- `DefaultBaseURL` is the document's first server URL, when it is absolute.
- JSON bodies, `application/x-www-form-urlencoded` forms, and `multipart/form-data` forms with file fields are supported.
- Nullable fields are pointers. A required struct field that would make a type contain itself by value becomes a pointer.
- Names follow Go conventions for initialisms: `id` becomes `ID`, `JsonError` becomes `JSONError`.

The generator reads the subset of OpenAPI 3.1 that `unswag gen` writes. Before generating, it checks the document; a construct outside that subset is an error that names its JSON pointer. Examples are `oneOf`, `allOf`, unions other than "X or null", references outside schemas or to other files, status patterns such as `2XX`, empty `content`, `null` where an object is expected, parameter `style`, `explode` other than `false` on a query array, parameters that are not scalars, arrays of scalars, or (in query) maps of scalars, and object bodies with a media type other than JSON or a form.

`-tags a,b` generates only the operations that have one of the tags, and only the schemas, global parameters and global responses they use. A list that matches no operation is an error.

A field set to `null` is read as absent, as `encoding/json` reads it.

### Swagger 2.0 input

`-spec` also takes a Swagger 2.0 document, such as one written by swag or published by a third party. The client generator converts it to OpenAPI 3.1 first and then applies the checks above, so an error names a JSON pointer in that converted form, except for conversion errors, which name one in the Swagger 2.0 document. The conversion:

- turns a body parameter into the request body under each `consumes` type, and `formData` parameters into an object body (multipart when a field is a file);
- maps `collectionFormat: csv` on a query or form array to one comma-separated value and `multi` to repeated values; `csv` is the only format of a path or header array, and other formats are errors;
- writes a response schema under the `produces` types that fit it, since Swagger 2.0 lists them per operation: a file (`type: file`, `format: binary`, also by reference) under the non-JSON types, or `application/octet-stream` when there are none, an object or array under the JSON types, with `*/*` read as JSON, and a string under every type; an error object of an operation that produces no JSON type (a PDF endpoint) is read as `application/json`; a binary body parameter likewise takes the non-JSON `consumes` types;
- reads `default` as an error response when the operation also lists a 2xx response, as go-swagger does, and as the success for any status otherwise;
- turns `x-nullable` into a null type, `format: byte` into base64, `type: file` and `format: binary` into bytes, an `integer` without a format into `int64` (as go-swagger does), and a boolean `exclusiveMinimum` or `exclusiveMaximum` into the bound it qualifies (dropped when there is no bound), and merges the properties of `allOf` members into one object, a later member's property replacing an earlier one of the same name (swag writes `Response{data=X}` this way); an `allOf` with a single reference and only a description, `x-nullable` or value keywords (`enum`, `default`, bounds) beside it stays that reference;
- sends each file of a form file array as its own part, whatever its `collectionFormat`;
- inlines global parameters and responses used by `$ref`, and lets operation parameters override path-level ones;
- names an operation without `operationId` after its method and path, as go-swagger does: `GET /pets/{id}` becomes `GetPetsID`.

References outside the document or to a missing definition, parameter or response, path item references, `allOf` members that refer back to the schema, `additionalProperties` beside `allOf`, more than one body parameter, collection formats other than `csv` and `multi`, and `trace` operations are errors. `discriminator` and vendor extensions under `paths` are ignored; a schema with a discriminator is generated as the object it describes. A definition that is only a reference back to itself through others (`A` is `B`, `B` is `A`) is `json.RawMessage`. Media types with parameters (`application/json;charset=utf-8`) count as their base type, and requests, form bodies included, send them as written.

A conversion error names a JSON pointer in the Swagger 2.0 document. A later error, from the checks that apply to every document, names one in the converted OpenAPI 3.1 document; `-openapi-out file` writes that document, with `-tags` applied, so the pointer can be followed. It does the same for OpenAPI 3.1 input. A field of the wrong JSON type, such as `"required": "true"`, is an error in either form.

### go-swagger compatibility

`-goswagger-compat` generates a client whose requests are the bytes that a go-swagger v0.33.1 client on go-openapi/runtime v0.28 sends for the same Swagger 2.0 document, and which reads responses as that client does. It is for replacing a go-swagger client without changing what an API receives. It takes only a Swagger 2.0 `-spec`, since go-swagger reads no other kind of document; an OpenAPI 3.1 document is an error. The generated API is unswag's (one package, a method per operation, `APIError`); the field types and tags follow go-swagger:

- A field is a pointer where go-swagger makes it one. A required scalar or object is a pointer without `omitempty`, so an unset one is sent as `null`. An optional scalar is a value with `omitempty`, unless go-swagger's rules make it a pointer: `x-nullable` or `x-isnullable`, a default, `readOnly`, `minLength: 0`, or bounds that make zero a valid value (`minimum: 0`, a range across zero).
- Arrays have no `omitempty` unless `x-omitempty` says so, so an unset array is sent as `null`. A reference to an array definition has `omitempty`. Maps have `omitempty`. Arrays and maps are never pointers.
- Fields are sorted by `x-order` and then by JSON name, so objects are sent with their keys in that order.
- Bodies are written by a `json.Encoder` that does not escape `<`, `>` and `&` and ends the body with a newline.
- `Accept` is the operation's `produces` list, one header value per media type, on every operation, including operations without a response body.
- An empty 2xx body decodes as the zero value. An error body decodes its first JSON value, so bytes after it are ignored, and an empty or `null` error body is the zero value of its type. An error body that does not decode into the type documented for its status is returned as the decoding error, not as an `*APIError`, as go-swagger returns it in place of its typed error.

The Swagger 2.0 conversion records what these rules need on the OpenAPI 3.1 form, which `-openapi-out` writes: `x-unswag-goswagger` on each property and `x-unswag-produces` on each operation.

The mode does not reproduce these go-swagger behaviours:

- A `format: date` string is a `strfmt.Date` struct in go-swagger, which `omitempty` does not leave out, so an unset optional one is sent as `"0001-01-01"`. The compat client leaves it out.
- A `format: date-time` string is a `strfmt.DateTime` in go-swagger, written with milliseconds (`"0001-01-01T00:00:00.000Z"` when unset). The compat client uses `time.Time`, written in RFC 3339 with only the fractional seconds it has (`"0001-01-01T00:00:00Z"` when unset).
- go-swagger's `strfmt` string types (`uuid`, `email`, `uri` and the other formats) marshal themselves with `json.Marshal`, which escapes `<`, `>` and `&`. The compat client writes them unescaped like other strings.
- go-swagger picks the response decoder by the response's Content-Type and fails on a type it has no consumer for, such as `application/problem+json`. The compat client decodes JSON whatever the Content-Type says.
- go-swagger sends a path parameter of `.` or `..` as it is. The compat client encodes it, as it does without the mode, so that it cannot change the request path.

`internal/goswaggerparity` is a separate module whose test generates both clients from a corpus with one property or operation per rule, sends every operation through both with its body unset, fully set and set to zero values, and requires byte-identical requests and the same reading of documented, undocumented, empty, `null`, trailing-garbage and non-JSON responses.

## Migrating from swag

```
unswag migrate swag -d . -compare docs/swagger.json
```

The command rewrites spellings that swag accepts and unswag rejects, and formats only the files it rewrote: lower-case operation keys such as `@summary`, the aliases `@Produces` and `@Accepts`, `@Body`, which swag ignores, `@Param` attribute names in any case (`Enums(a,b)` becomes `enums(a,b)`), `@Security A || B`, which becomes one `@Security` line per alternative (swag documents `||` as either scheme but writes a requirement for both; unswag follows the documented meaning), `@Security` lines that swag discards because a later empty `@Security` resets the list, `//@Key` without a space after `//`, and `required` or `optional` in the required field of `@Param`, which become `true` and `false`. A query or `formData` array without `collectionFormat` (other than `[]file`) gets the format swag used for it: the value of `@query.collection.format` (whose line is removed), or `-collection-format` when `swag init` ran with `--collectionFormat`, or `csv`, swag's default. Nothing is added for `multi`, which is unswag's default. `-dirs` adds directories as for `gen`. `-compare` also reports a query or form array whose format changed. `@Body x` becomes `@Accept x`, or is removed when the block already has `@Accept x`. The command then formats the changed files, runs `gen`, and, with `-compare`, prints the semantic differences from the swag-generated Swagger 2.0 document: operations, parameters, request bodies, response codes and schemas, component names, and property names. `-n` prints the rewrites without writing files.

The remaining differences are usually of three kinds:

- Property names. swag converts Go field names without a `json` tag to camelCase. `encoding/json` does not, and unswag documents what `encoding/json` sends.
- Component names. swag sometimes names a component by its full import path because of a collision with a type that the document never references. unswag only considers referenced types.
- Errors that swag ignores, which unswag reports: a status code documented twice, two handlers documenting the same route, and a path parameter declared with `in: query`.

## Annotations

[docs/annotations.md](docs/annotations.md) is the grammar reference. The grammar is a strict subset of swag's. An unknown key is an error that suggests the closest known key, so a misspelling such as `@Sumary` does not silently drop information.

## Type resolution

swag with `--parseDependency` parses every package the scanned code imports, directly or not. unswag parses only the packages that contain annotations, then loads other packages when a type reference reaches them, and parses each package once.

unswag locates packages without starting the `go` command in the usual case. It reads `go.work`, `go.mod`, `replace` directives, and `vendor/modules.txt`, and maps an import path to a directory in a workspace module, `vendor/`, a replacement, or the module cache. Module paths without a dot are supported. It finds the module cache through `GOMODCACHE`, the `go env -w` file, or `GOPATH`. If a path cannot be placed this way, unswag runs `go list -find` for it, and for a standard-library type it does not know it runs `go env GOROOT` once when `GOROOT` is unset. `-timings` reports how many times the go command ran. A directory under a workspace module that has its own `go.mod` is a nested module and resolves to the version the main module requires.

Build constraints are evaluated for the host's GOOS and GOARCH, or for `GOOS`, `GOARCH` and `CGO_ENABLED` when they are set. A package whose files are all excluded is skipped. A malformed `//go:build` line is an error. Files are selected for parsing by a case-insensitive search for `@router`, `@title`, `@success`, `@failure` and `@response`, so a misspelt key is reported rather than ignored.

## Development

```
go test ./...                                   # all tests
go test ./internal/cli -update                  # rewrite golden files after an intended change
go test ./internal/annotfmt -run '^$' -fuzz FuzzFormat -fuzztime 60s
(cd internal/swagparity && go test ./...)       # byte-for-byte comparison with swag's formatter
UNSWAG_PERF=1 go test ./internal/cli -run TestPerformanceCeiling
go test ./internal/cli -run '^$' -bench .
```

Most tests drive the CLI in-process against small modules in `testdata/projects`:

- `petstore` covers the supported annotations. Its test generates the document, documentation, and client; compares them with golden files; validates the document against the official OpenAPI 3.1 JSON Schema; checks that the output does not depend on `GOMAXPROCS`; and runs `go test` in the generated module. That module's test serves the real handlers and the generated documentation handler, and calls every operation through the generated client.
- The petstore module also has a WebDriver test of the page (`TestDocsInBrowser`), which runs when `UNSWAG_WEBDRIVER` names a WebDriver server; CI runs it with headless Chrome.
- `errors` has one mistake per diagnostic, and the test compares the full error output with a golden file.
- `workspace` and `vendored` resolve types through a `go.work` workspace, a `replace` directive, the module cache, and `vendor/`, and assert that the `go list` fallback does not run.
- `jsonrules` has one type per `encoding/json` rule unswag follows. Its test runs a program that marshals those types and validates the real output against the generated schemas.
- `clientedge` covers cookies, array parameter styles, optional zero values, absent optional files, a `default` success response, and a required recursive struct, through the generated client against real handlers.
- `swagstyle` is written in swag's spelling. Its test runs `migrate swag` and compares with a Swagger 2.0 document that swag generated.

`internal/swagparity` is a separate module so that unswag does not depend on swag. Its test formats 3000 randomly generated annotation blocks with both tools and requires identical output.
