// Package apierr holds the API's error body.
package apierr

import (
	"encoding/json"
	"net/http"
)

// Error is the body of every error response.
type Error struct {
	// Machine-readable error code.
	Code string `json:"code" validate:"required" example:"not_found"`
	// Human-readable message.
	Message string `json:"message" validate:"required"`
}

// Write sends an error response.
func Write(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Error{Code: code, Message: msg})
}
