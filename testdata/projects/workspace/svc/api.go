// Package svc reaches types through every kind of module location.
package svc

import (
	"net/http"

	"corp/lib"
	"example.com/dep"
	"example.com/forked"
	"example.com/repl"
	shared "example.com/shared/models"
	"example.com/svc/models"
	"github.com/gofrs/uuid/v5"
)

//	@title		Workspace
//	@version	1

// Everything is the response of Get.
type Everything struct {
	Shared shared.Pet `json:"shared"`
	Local  models.Pet `json:"local"`
	Item   repl.Item  `json:"item"`
	Value  dep.Value  `json:"value"`
	// Corp is in a module whose path has no dot.
	Corp lib.Thing `json:"corp"`
	// Fork must come from ../forked, not the module cache.
	Fork forked.Value `json:"fork"`
	// ID is a known type under a major version path.
	ID uuid.UUID `json:"id"`
}

// Get godoc
//
//	@Success	200	{object}	Everything
//	@Router		/ [get]
func Get(w http.ResponseWriter, r *http.Request) {}
