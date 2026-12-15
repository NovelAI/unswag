// Package nomarker has an operation whose only route line is misspelt.
package nomarker

import "net/http"

// Lost godoc
//
//	@Success	204
//	@Routr		/lost [get]
func Lost(w http.ResponseWriter, r *http.Request) {}
