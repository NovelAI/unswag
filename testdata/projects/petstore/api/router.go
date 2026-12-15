// Package api is the petstore API used by slopapi's end-to-end tests.
package api

import (
	"net/http"
	"sync"

	"example.com/petstore/api/models"
)

//	@title			Petstore API
//	@version		1.2.0
//	@description	A pet store used to test slopapi.
//	@description
//	@description	It uses every annotation slopapi supports.
//	@BasePath		/
//	@contact.name	API Support
//	@license.name	MIT

//	@securityDefinitions.apikey	ApiKeyAuth
//	@in							header
//	@name						Authorization
//	@description				Send `Bearer <token>` from POST /login.

//	@tag.name			pets
//	@tag.description	Pets in the store.

// NewHandler returns the API's HTTP handler.
func NewHandler() http.Handler {
	s := &store{pets: map[int64]*models.Pet{}, photos: map[int64][]byte{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login", s.Login)
	mux.HandleFunc("GET /pets", s.auth(s.ListPets))
	mux.HandleFunc("POST /pets", s.auth(s.CreatePet))
	mux.HandleFunc("GET /pets/{id}", s.auth(s.GetPet))
	mux.HandleFunc("PUT /pets/{id}", s.auth(s.ReplacePet))
	mux.HandleFunc("DELETE /pets/{id}", s.auth(s.DeletePet))
	mux.HandleFunc("PUT /pets/{id}/photo", s.auth(s.UploadPhoto))
	mux.HandleFunc("GET /pets/{id}/photo", s.auth(s.GetPhoto))
	mux.HandleFunc("GET /pets/{id}/card", s.auth(s.GetCard))
	mux.HandleFunc("GET /internal/stats", s.Stats)
	return mux
}

type store struct {
	mu     sync.Mutex
	nextID int64
	pets   map[int64]*models.Pet
	photos map[int64][]byte
}
