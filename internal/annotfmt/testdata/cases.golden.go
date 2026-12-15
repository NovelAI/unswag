package p

// Op godoc
//
//	@Summary		Get a thing
//	@Description	Two   spaces stay inside a description.
//	@Param			id		path		string				true	"The ID"	default(3)
//	@Param			body	body		map[string]Thing	true	"body {with braces} and spaces"
//	@Success		200		{object}	Thing				"ok"
//	@Failure		400,404	{object}	Err
//	@Router			/things/{id} [get]
func Op() {}

//	@title			X
//	@version		1
//	@description	Floating groups are aligned but not doc-formatted.

//	@securityDefinitions.apikey	Key
//	@in							header
//	@name						Authorization

func F() {
	// @Summary inside a function body stays as written
	_ = 0
}

// T has a schema name override.
//
//	@name	Renamed
type T struct{}

// @someone wrote this comment; unknown keys alone are not annotations.
func G() {}

// Directive godoc
//
//	@Summary	Directive moves to the end, as gofmt does
//	@Router		/d [get]
//
//go:generate echo hi
func D() {}

// Already godoc
//
//	@Summary	Already formatted
//	@Router		/already [get]
func Already() {}

// Grouped type specs carry their own comments.
type (
	// Inner is renamed.
	//	@name	Renamed2
	Inner struct{}
)

// Trailer is renamed by a trailing comment.
type Trailer int //	@name	Trail
