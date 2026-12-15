package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"example.com/petstore/api/apierr"
	"example.com/petstore/api/models"
)

const token = "secret-token"

// LoginResponse holds a bearer token.
type LoginResponse struct {
	Token string `json:"token" validate:"required"`
}

// UpdateResult reports what ReplacePet changed.
type UpdateResult struct {
	Changed []string `json:"changed" validate:"required"`
}

// Stats is internal.
type Stats struct {
	Pets int `json:"pets"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *store) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			apierr.Write(w, http.StatusUnauthorized, "unauthorized", "missing or bad token")
			return
		}
		h(w, r)
	}
}

func (s *store) pet(w http.ResponseWriter, r *http.Request) *models.Pet {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, "bad_id", "id must be an integer")
		return nil
	}
	p := s.pets[id]
	if p == nil {
		apierr.Write(w, http.StatusNotFound, "not_found", "no such pet")
	}
	return p
}

// Login godoc
//
//	@Summary	Log in
//	@Tags		auth
//	@Accept		x-www-form-urlencoded
//	@Produce	json
//	@Param		username	formData	string	true	"User name"
//	@Param		password	formData	string	true	"Password"
//	@Success	200			{object}	LoginResponse
//	@Failure	401			{object}	apierr.Error	"Wrong password"
//	@Router		/login [post]
func (s *store) Login(w http.ResponseWriter, r *http.Request) {
	if r.PostFormValue("password") != "hunter2" || r.PostFormValue("username") == "" {
		apierr.Write(w, http.StatusUnauthorized, "bad_login", "wrong user name or password")
		return
	}
	writeJSON(w, http.StatusOK, LoginResponse{Token: token})
}

// ListPets godoc
//
//	@Summary		List pets
//	@Description	Lists pets, optionally filtered.
//	@Description
//	@Description	Results are sorted by ID.
//	@Tags			pets
//	@Produce		json
//	@Security		ApiKeyAuth
//	@Param			species			query		models.Species	false	"Only pets of this species"
//	@Param			tag				query		[]string		false	"Only pets with all of these tags"
//	@Param			limit			query		int				false	"Page size"	minimum(1)	maximum(100)	default(20)
//	@Param			X-Request-ID	header		string			false	"Echoed back in X-Request-ID"
//	@Success		200				{object}	models.PetList
//	@Header			200				{string}	X-Request-ID	"The request ID"
//	@Failure		401				{object}	apierr.Error
//	@Router			/pets [get]
func (s *store) ListPets(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	limit := 20
	if v := q.Get("limit"); v != "" {
		limit, _ = strconv.Atoi(v)
	}
	list := models.PetList{Items: []models.Pet{}}
	ids := make([]int64, 0, len(s.pets))
	for id := range s.pets {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		p := s.pets[id]
		if sp := q.Get("species"); sp != "" && string(p.Species) != sp {
			continue
		}
		ok := true
		for _, t := range q["tag"] {
			ok = ok && slices.Contains(p.Tags, t)
		}
		if ok && len(list.Items) < limit {
			list.Items = append(list.Items, *p)
		}
	}
	list.Total = len(list.Items)
	w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	writeJSON(w, http.StatusOK, list)
}

// CreatePet godoc
//
//	@Summary	Add a pet
//	@Tags		pets
//	@Accept		json
//	@Produce	json
//	@Security	ApiKeyAuth
//	@Param		pet	body		models.NewPet	true	"The pet"
//	@Success	201	{object}	models.Pet
//	@Failure	400	{object}	apierr.Error
//	@Failure	401	{object}	apierr.Error
//	@Router		/pets [post]
func (s *store) CreatePet(w http.ResponseWriter, r *http.Request) {
	var in models.NewPet
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name == "" {
		apierr.Write(w, http.StatusBadRequest, "bad_body", "name is required")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	p := &models.Pet{
		Base:    models.Base{ID: s.nextID, CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		Name:    in.Name,
		Species: in.Species,
		Status:  models.StatusAvailable,
		Tags:    in.Tags,
		Chip:    models.ChipID{0xde, 0xad, 0xbe, 0xef},
		Born:    models.Date{Y: 2024, M: 5, D: 6},
		Score:   7,
	}
	s.pets[p.ID] = p
	writeJSON(w, http.StatusCreated, p)
}

// GetPet godoc
//
//	@Summary	Get a pet
//	@Tags		pets
//	@Produce	json
//	@Security	ApiKeyAuth
//	@Param		id		path		int64	true	"Pet ID"
//	@Success	200		{object}	models.Pet
//	@Failure	400,404	{object}	apierr.Error
//	@Failure	401		{object}	apierr.Error
//	@Router		/pets/{id} [get]
func (s *store) GetPet(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.pet(w, r); p != nil {
		writeJSON(w, http.StatusOK, p)
	}
}

// ReplacePet godoc
//
//	@Summary	Replace a pet
//	@Tags		pets
//	@Accept		json
//	@Produce	json
//	@Security	ApiKeyAuth
//	@Param		id	path		int64			true	"Pet ID"
//	@Param		pet	body		models.NewPet	true	"The new pet data"
//	@Success	200	{object}	UpdateResult	"The pet existed"
//	@Success	201	{object}	models.Pet		"The pet was created"
//	@Failure	401	{object}	apierr.Error
//	@Router		/pets/{id} [put]
func (s *store) ReplacePet(w http.ResponseWriter, r *http.Request) {
	var in models.NewPet
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		apierr.Write(w, http.StatusBadRequest, "bad_body", err.Error())
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pets[id]
	if p == nil {
		p = &models.Pet{Base: models.Base{ID: id}, Name: in.Name, Species: in.Species, Tags: in.Tags}
		s.pets[id] = p
		writeJSON(w, http.StatusCreated, p)
		return
	}
	var changed []string
	if p.Name != in.Name {
		changed = append(changed, "name")
	}
	if p.Species != in.Species {
		changed = append(changed, "species")
	}
	p.Name, p.Species, p.Tags = in.Name, in.Species, in.Tags
	writeJSON(w, http.StatusOK, UpdateResult{Changed: changed})
}

// DeletePet godoc
//
//	@Summary	Remove a pet
//	@ID			removePet
//	@Tags		pets
//	@Security	ApiKeyAuth
//	@Param		id	path	int64	true	"Pet ID"
//	@Success	204
//	@Failure	404	{object}	apierr.Error
//	@Router		/pets/{id} [delete]
func (s *store) DeletePet(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.pet(w, r); p != nil {
		delete(s.pets, p.ID)
		w.WriteHeader(http.StatusNoContent)
	}
}

// UploadPhoto godoc
//
//	@Summary	Upload a photo
//	@Tags		pets
//	@Accept		mpfd
//	@Security	ApiKeyAuth
//	@Param		id		path		int64	true	"Pet ID"
//	@Param		photo	formData	file	true	"PNG image"
//	@Param		caption	formData	string	false	"Caption"
//	@Success	204		"Stored"
//	@Failure	400		{object}	apierr.Error
//	@Router		/pets/{id}/photo [put]
func (s *store) UploadPhoto(w http.ResponseWriter, r *http.Request) {
	f, _, err := r.FormFile("photo")
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, "no_photo", err.Error())
		return
	}
	b, _ := io.ReadAll(f)
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.pet(w, r); p != nil {
		s.photos[p.ID] = append(b, []byte(r.FormValue("caption"))...)
		w.WriteHeader(http.StatusNoContent)
	}
}

// GetPhoto godoc
//
//	@Summary	Download a photo
//	@Tags		pets
//	@Produce	png
//	@Security	ApiKeyAuth
//	@Deprecated
//	@Param		id	path		int64	true	"Pet ID"
//	@Success	200	{file}		file	"The photo followed by its caption"
//	@Failure	404	{object}	apierr.Error
//	@Router		/pets/{id}/photo [get]
func (s *store) GetPhoto(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.pet(w, r); p != nil {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(s.photos[p.ID])
	}
}

// GetCard godoc
//
//	@Summary		Get a pet's card
//	@Description	Send `Accept: application/json` for JSON; the default is a zip file.
//	@Tags			pets
//	@Produce		application/zip,json
//	@Security		ApiKeyAuth
//	@Param			id	path		int64			true	"Pet ID"
//	@Success		200	{file}		file			"A zip file with card.txt"
//	@Success		200	{object}	models.PetCard	"The card as JSON"
//	@Router			/pets/{id}/card [get]
func (s *store) GetCard(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pet(w, r)
	if p == nil {
		return
	}
	card := models.PetCard{Title: p.Name, Lines: []string{"species: " + string(p.Species)}}
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeJSON(w, http.StatusOK, card)
		return
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, _ := zw.Create("card.txt")
	_, _ = f.Write([]byte(card.Title))
	_ = zw.Close()
	w.Header().Set("Content-Type", "application/zip")
	_, _ = w.Write(buf.Bytes())
}

// Stats godoc
//
//	@Summary	Internal statistics
//	@Tags		internal
//	@Success	200	{object}	Stats
//	@Router		/internal/stats [get]
func (s *store) Stats(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, http.StatusOK, Stats{Pets: len(s.pets)})
}
