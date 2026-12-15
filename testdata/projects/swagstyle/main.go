// Package main is written the way swag accepts it, aliases included, to test
// `slopapi migrate swag`.
package main

import "net/http"

//	@title		Swag style
//	@version	1.0
//	@BasePath	/

//	@securityDefinitions.apikey	KeyA
//	@in							header
//	@name						X-A

//	@securityDefinitions.apikey	KeyB
//	@in							header
//	@name						X-B

// Note is a note.
//
//	@Description	A note written by a user.
type Note struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
}

// ErrorBody is an error.
type ErrorBody struct {
	Message string `json:"message"`
}

// GetNote godoc
//
//	@summary		Get a note
//	@description	Lower-case keys work in swag.
//	@Produces		application/json
//	@Param			id	path		int	true	"Note ID"
//	@success		200	{object}	Note
//	@Failure		404	{object}	ErrorBody
//	@Router			/notes/{id} [get]
func GetNote(w http.ResponseWriter, r *http.Request) {}

// CreateNote godoc
//
//	@Summary	Create a note
//	@Accept		json
//	@Body		json
//	@Produce	json
//	@Param		note	body		Note	true	"The note"
//	@Success	201		{object}	Note
//	@Router		/notes [post]
func CreateNote(w http.ResponseWriter, r *http.Request) {}

// UploadNote godoc
//
//	@Summary	Upload a note as text
//	@Body		text/plain
//	@Param		note	body	string	true	"The note"
//	@Success	204
//	@Router		/notes/upload [post]
func UploadNote(w http.ResponseWriter, r *http.Request) {}

// Login godoc
//
//	@Summary	Log in with a form
//	@Accept		x-www-form-urlencoded
//	@Param		user		formData	string	true	"User"
//	@Param		password	formData	string	true	"Password"
//	@Success	204
//	@Router		/login [post]
func Login(w http.ResponseWriter, r *http.Request) {}

// Search godoc
//
//	@Summary	Search with swag's attribute spellings
//	@Param		kind	query	string	false	"Kind"	Enums(a, b)
//	@Param		q		query	string	false	"Query"	maxLength(5)
//	@Security	KeyA || KeyB
//	@Security
//	@Success	204
//	@Router		/search [get]
func Search(w http.ResponseWriter, r *http.Request) {}

// Either godoc
//
//	@Summary	Either key; swag writes one requirement with both
//	@Security	KeyA || KeyB
//	@Success	204
//	@Router		/either [get]
func Either(w http.ResponseWriter, r *http.Request) {}

func main() {}
