// Package shouting has no correctly spelt annotation at all; gen must still
// find it and report the key.
package shouting

import "net/http"

// Loud godoc
//
//	@ROUTER	/loud [get]
func Loud(w http.ResponseWriter, r *http.Request) {}
