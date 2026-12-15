package main

import "net/http"

// Plain godoc
// @Summary   Only spacing differs from swag fmt's layout
// @Success 204
// @Router /plain [get]
func Plain(w http.ResponseWriter, r *http.Request) {}
