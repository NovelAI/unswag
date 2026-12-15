// Package vendored reaches a type in vendor/.
package vendored

import (
	"net/http"

	"example.com/vdep"
)

//	@title		Vendored
//	@version	1

// Get godoc
//
//	@Success	200	{object}	vdep.Thing
//	@Router		/ [get]
func Get(w http.ResponseWriter, r *http.Request) {}
