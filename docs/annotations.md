# Annotation grammar

An annotation line is a comment line of the form `//`, at least one space or tab, `@`, a key, and an optional body. Keys are case-sensitive. A body is the rest of the line with surrounding whitespace removed.

Fields in a body are separated by spaces or tabs. A field that contains `"quotes"`, `(parentheses)`, `{braces}`, or `[brackets]` extends to the matching closing character, so `"two words"` and `map[string]Item` are single fields.

## Operation block

An operation block is the doc comment of a function and contains `@Router`. A comment group that contains `@Router` but is not a function's doc comment, for example because a blank line separates it from the function, is an error.

| Key | Body | Meaning |
|---|---|---|
| `@Summary` | text | One-line summary. At most one. |
| `@Description` | text | Description. Repeatable; lines are joined with a newline, and an empty `@Description` adds a blank line. |
| `@Tags` | `a,b` | Tags. The first tag groups the operation in the HTML documentation. |
| `@Accept` | MIME types | Request media types, comma-separated. Default `application/json`. |
| `@Produce` | MIME types | Response media types, comma-separated. Default `application/json`. |
| `@Param` | see below | A parameter or the request body. |
| `@Success`, `@Failure`, `@Response` | see below | A response. |
| `@Header` | `code {kind} Name "description"` | A response header. `code` may be `all` or a comma-separated list. |
| `@Security` | `Name` or `Name[scope,scope]`, or nothing | Required security scheme. Several lines are alternatives; `A && B` on one line requires both. An empty `@Security` means the operation needs no credentials, overriding the general `@security`; it cannot be combined with other `@Security` lines. Without `@Security` the operation inherits the general `@security`. |
| `@ID` | identifier | The operationId. Default: the Go function name. At most one. |
| `@Deprecated` | none | Marks the operation as deprecated. |
| `@Router` | `/path/{param} [method]` | Path and method. Exactly one per operation. The path starts with `/`. |

These MIME aliases are accepted in `@Accept` and `@Produce`: `json`, `xml`, `plain`, `html`, `mpfd` (multipart/form-data), `x-www-form-urlencoded`, `json-api`, `json-stream`, `octet-stream`, `png`, `jpeg`, `gif`, `event-stream`. Any other word must have the form `type/subtype`, so a misspelling such as `jsno` is an error. A type listed twice, also once as an alias and once in full, counts once.

A line written as `//@Router` without a space after `//` is an error that asks for `// @Router`. swag reads such lines; `unswag migrate swag` adds the space.

### @Param

```
@Param name in type required "description" attribute(value)...
```

- `in` is one of `path`, `query`, `header`, `cookie`, `body`, `formData`.
- `type` is a swag primitive (`string`, `integer`, `number`, `boolean`, `file`, `object`), a Go basic type (`int`, `int64`, `float32`, and so on), or a Go type expression resolved from the annotated file: `Item`, `models.Item`, `[]string`, `map[string]models.Item`.
- A path, query, header or cookie parameter must be a scalar, an array of scalars, or (in query) a map of scalars. A struct is an error; list its fields as separate parameters. swag expands a struct query parameter into its fields; unswag does not.
- `required` is `true` or `false`, exactly. Path parameters must be required.
- A parameter name and location may appear once per operation, and a `formData` name once.
- Attributes: `default`, `enums` (comma-separated), `minimum`, `maximum`, `minlength`, `maxlength`, `format`, `example`, `collectionFormat`.
- `collectionFormat(csv)` on a query array sends one comma-separated value (`explode: false` in the document); on a `formData` array it sends one comma-separated field (an `encoding` entry with `style: form, explode: false`). `collectionFormat(multi)`, the default, repeats the parameter or field. Other formats, and `collectionFormat` on other parameters, are an error. swag's default for both is `csv`; `unswag migrate swag` writes out the format swag used.
- On an array or map parameter, `enums`, `minimum`, `maximum`, `minlength`, `maxlength` and `format` constrain the elements. `minlength` and `maxlength` cannot be negative.

A `body` parameter becomes the request body, with one entry per `@Accept` media type. Under a media type other than JSON or a form, the body is sent as text or bytes, so its type must be `string` or `file`. Under a form media type, the body must be a struct whose fields are scalars, files, or arrays of them. `formData` parameters become one object request body; each field must be a scalar, a file, or an array of them. Its media type is `multipart/form-data` when any field has type `file` or `@Accept` lists it, and `application/x-www-form-urlencoded` otherwise. An operation cannot have both.

Every `{name}` in the route needs a matching `path` parameter, and every `path` parameter needs a `{name}` in the route.

### @Success, @Failure, @Response

```
@Success code {kind} type "description"
@Success code "description"
@Success code
```

- `code` is a three-digit status code from 100 to 599, `default`, or a comma-separated list of them. A `default` written only with `@Failure` describes errors: the document marks it with `x-unswag-failure`, and generated clients do not decode it as success.
- `kind` is `object` or `array` (followed by a type, as for `@Param`), or `string`, `integer`, `number`, `boolean`, or `file`. A primitive kind takes no type; swag's repeated forms (`{string} string`, `{integer} int`) and `file` or `binary` after `{string}` or `{file}` are accepted, and any other word after a primitive kind is an error.
- The description defaults to the HTTP status text.

Each line takes the `@Produce` types that fit its kind: `{file}` takes binary types (not JSON, XML or text), `{string}` takes any type, `{object}` and `{array}` take JSON and XML types and, on `@Success` lines, `text/event-stream`, and the other kinds take JSON, XML and text types. A non-file line that no `@Produce` type fits uses `application/json`, which covers a JSON error body on a binary endpoint. A `{file}` line with no binary `@Produce` type is an error.

One status code may appear on several lines when the lines describe different media types:

```
@Produce application/zip,application/json
@Success 200 {file} file "A zip archive"
@Success 200 {object} Card "The same content as JSON"
```

Two lines that claim the same status code and media type are an error.

Composed response types such as `Envelope{data=Item}` are not supported.

## General block

The general block holds information about the whole API. It is every comment group with at least one general key, or a key that looks like a misspelt one (`@lisence.name`, `@hostname`), in the one file that contains `@title`, except operation blocks, comments inside function bodies, and comments of types, fields, vars and consts. Function docs count, so the block can sit above `main`. Keys are matched in any case when finding the block, so `@Title` is reported as a misspelling rather than ignored. Two files with `@title` are an error, and so are two security schemes or tags with the same name.

| Key | Meaning |
|---|---|
| `@title`, `@version` | Required. |
| `@description` | Repeatable, joined with newlines. |
| `@termsOfService`, `@contact.name`, `@contact.url`, `@contact.email`, `@license.name`, `@license.url` | Info fields. |
| `@host`, `@BasePath`, `@schemes` | Server URLs. With `@host`, one server per scheme (default `https`); otherwise `@BasePath` alone. `@schemes` takes `http`, `https`, `ws` and `wss`, separated by spaces or commas. |
| `@externalDocs.description`, `@externalDocs.url` | External documentation. |
| `@tag.name`, followed by `@tag.description`, `@tag.docs.url`, `@tag.docs.description` | A tag. The order of `@tag.name` lines sets the order of groups in the HTML documentation. |
| `@securityDefinitions.apikey Name`, followed by `@in` and `@name` | An API key scheme. `@in` is `header`, `query` or `cookie`. `@description` lines directly after it describe the scheme. |
| `@securityDefinitions.basic Name`, `@securityDefinitions.bearer Name` | HTTP basic and bearer schemes. |
| `@security Name` | The security every operation without its own `@Security` requires, with the same syntax as `@Security`. Several lines are alternatives. |

## Spellings that are errors

swag accepts keys in any case and some aliases. unswag reports each of these as an error that names the canonical key: `@Produces` (`@Produce`), `@Accepts` (`@Accept`), lower-case operation keys such as `@summary` and `@description` in an operation block, and keys that swag ignores, such as `@Body`. `unswag migrate swag` rewrites them.

## Types

### Named types and component names

A named struct type becomes a component schema named `<package name>.<Type>`, for example `models.Pet`. When two referenced types have the same name, both use the import path with `/`, `.`, and `-` replaced by `_`, for example `example_com_svc_models.Pet`. A `@name` line in the type's doc comment, or a trailing `//@name Name` comment, sets the name explicitly. Component names may only contain letters, digits, `.`, `-` and `_`.

A named type with constants of that type becomes a component with `enum` and `x-enum-varnames`, in source order. Constants are evaluated with `go/types`, so `iota` expressions work.

A named type that refers to itself, such as `type Tree map[string]Tree`, becomes a component so that the reference can be a `$ref`. Any other named type is replaced by its underlying type. Aliases are transparent. Generic types, also when embedded, are an error.

### Type mapping

| Go | Schema |
|---|---|
| `string` | `string` |
| `bool` | `boolean` |
| `int` | `integer` |
| `int8` to `int32`, `uint8`, `uint16`, `rune`, `byte` | `integer`, format `int32` |
| `int64`, `uint32` | `integer`, format `int64` |
| `uint`, `uint64`, `uintptr` | `integer`, format `uint64` |
| `float32` | `number`, format `float` |
| `float64` | `number` |
| `[]byte`, and a slice of any type of kind `uint8` without its own marshaler | `string`, contentEncoding `base64` |
| `[]T`, `[N]T` (including `[N]byte`) | `array` of `T` |
| `map[K]V` | `object` with additionalProperties `V` |
| `any`, `interface{...}`, `error` | any value (`{}`); `encoding/json` writes an error as `null` or its fields, never its message. `interface{}` is accepted in a response type too: `{object} map[string]interface{}` |
| `time.Time` | `string`, format `date-time` |
| `time.Duration` | `integer`, format `int64` |
| `json.RawMessage` | any value |
| `json.Number` | `number` |
| `uuid.UUID` (google, gofrs, satori) | `string`, format `uuid` |
| `*big.Int` | `integer` (a `big.Int` value encodes as `{}`) |
| `decimal.Decimal` (shopspring) | `string`, format `decimal` |
| a type with a `MarshalText` method and no `MarshalJSON` | `string` |
| a struct embedding a type with `MarshalJSON` or `MarshalText` (`struct{ time.Time }`), at any depth or through an alias | the embedded type's form, since `encoding/json` uses the promoted method; two at the same depth, also the same type reached by two paths, cancel out, and then the embedded fields are promoted. A method declared on the struct itself hides promoted ones of the same name, even with a pointer receiver. `MarshalJSON`, declared or promoted, takes precedence over `MarshalText` |

A method with a pointer receiver is in a value's method set only when the value is addressable. unswag treats a value reached through a pointer, and a slice element, as addressable, and everything else as not, which matches `json.Marshal` of a value. A struct component is built once, so the fields of a struct inside a slice are treated as not addressable; a handler that marshals a pointer (`json.Marshal(&v)`) makes more values addressable than the schema shows.

A defined type (`type MyTime time.Time`) does not inherit methods, so it is documented by its underlying structure: `{}` for `MyTime`, the fields for a defined type over a struct.

Other types, including `url.URL` and `sql.NullString`, are documented by their fields, which is what `encoding/json` writes for them.

A struct type with its own `MarshalJSON` method is documented by its fields, as swag does. Its JSON form may differ; `swaggertype` overrides the schema. A non-struct type with its own `MarshalJSON` (an integer enum written as strings, for example) has an empty schema, which allows any value, because its fields say nothing about its JSON form.

In a type's comments, `@name` and `@Description` are matched exactly; the same key in another case is an error.

### Struct fields

Fields follow `encoding/json`:

- The property name is the `json` tag name, or the Go field name when the tag has no name. A tag name with a quote or a backslash is an error: Go 1.27's `encoding/json` ends the name there. swag converts untagged names to camelCase; unswag does not, because `encoding/json` does not.
- A field tagged exactly `json:"-"` is skipped; `json:"-,"` names it `-`. Unexported fields are skipped.
- Fields of an embedded struct without a `json` name are promoted, also from an unexported embedded struct, and so are the fields of a struct field tagged `json:",embed"` (Go 1.27). `,embed` on a field that is not a struct is an error. An unexported embedded non-struct is skipped. When several fields have one name, the shallowest wins; at the same depth a tagged field wins over untagged ones, and otherwise the name is dropped.
- `json:",string"` makes a field of bool, number or string kind a string, judged by the Go kind as in `encoding/json`; on other kinds, including `time.Time` and `[]byte`, it has no effect, and a marshaler of the field's type takes precedence over it.
- A pointer, slice or map field without `omitempty` or `omitzero` is nullable, because `encoding/json` writes `null` for nil: `type: [T, "null"]`, or `anyOf: [{$ref}, {type: null}]` for a component. Elements of a slice and values of a map that can be nil are nullable too. A type with its own value-receiver marshaler decides itself, so a nil `net.IP` (`""`) is not nullable. A nullable field with an enum also allows `null` in the enum.
- A field is required when its `validate` or `binding` tag contains `required`. In a schema that only responses use, a field that `encoding/json` always writes is required too: one without `omitempty` or `omitzero` that is not promoted through an embedded pointer, which `encoding/json` skips when nil. Such a field can still be nullable. A schema that a request body or parameter reaches, directly or through other schemas, keeps only the tag rule, because the server accepts those fields missing. Generated clients then use values instead of pointers for the fields a response always carries.
- The field's doc comment, or its trailing line comment, is the property description.

Struct tags:

| Tag | Effect |
|---|---|
| `swaggerignore:"true"` | Skip the field. |
| `swaggertype:"string"`, `"array,integer"`, `"primitive,integer"` | Replace the schema. |
| `example:"v"`, `default:"v"` | `examples` and `default`, parsed as the field's type; for arrays, a comma-separated list parsed as the element type. |
| `enums:"a,b"` | `enum`; on an array field, the enum constrains the elements. |
| `format:"date"` | `format`. |
| `minimum:"0"`, `maximum:"10"` | Numeric bounds. |
| `validate:"min=1,max=64"` (also `gte`, `lte`, `len`) | `minLength`/`maxLength` on strings, `minItems`/`maxItems` on arrays, `minimum`/`maximum` on numbers. A negative length is an error. |
| `validate:"oneof=a b"` | `enum`, unless `enums` is set. |
| `validate:"email"`, `"url"`, `"uuid"` | `format` `email`, `uri`, `uuid`. |

gin's `binding` tag is read with the same rules as `validate`. Rules after `dive` apply to elements and are ignored.

## Type lookup in annotations

A type in an annotation is resolved from the annotated file's imports. When the file does not import the qualifier, unswag tries the imports of the other files in the same package, then every package in the main module with that package name. If more than one such package declares the type, the reference is an error that asks for an import.
