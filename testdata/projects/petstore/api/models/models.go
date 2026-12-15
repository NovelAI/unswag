// Package models holds the petstore's data types.
package models

import (
	"encoding/hex"
	"fmt"
	"time"
)

// Species is the kind of animal.
type Species string

const (
	SpeciesDog Species = "dog"
	SpeciesCat Species = "cat"
	// A bird.
	SpeciesBird Species = "bird"
)

// Status is the adoption status.
type Status int

const (
	StatusAvailable Status = iota + 1
	StatusPending
	StatusAdopted
)

// Base has the fields every stored object has.
type Base struct {
	ID int64 `json:"id" validate:"required"`
	// When the object was created.
	CreatedAt time.Time `json:"createdAt" validate:"required"`
}

// Pet is a pet in the store.
type Pet struct {
	Base
	Name    string   `json:"name" validate:"required,min=1,max=64" example:"Rex"`
	Species Species  `json:"species" validate:"required"`
	Status  Status   `json:"status"`
	Tags    []string `json:"tags,omitempty" validate:"max=10"`
	// Owner is null until the pet is adopted.
	Owner      *Owner            `json:"owner"`
	Nickname   *string           `json:"nickname"`
	Weight     float64           `json:"weight,omitempty" minimum:"0"`
	Attributes map[string]string `json:"attributes,omitempty"`
	// The pet's mother or father, if known.
	Parent   *Pet   `json:"parent,omitempty"`
	Chip     ChipID `json:"chip"`
	Secret   string `json:"-"`
	Internal string `json:"internal,omitempty" swaggerignore:"true"`
	Score    int    `json:"score,string,omitempty"`
	Born     Date   `json:"born,omitzero" swaggertype:"string" format:"date"`
	private  int
}

// Owner adopted a pet.
type Owner struct {
	Name  string `json:"name" validate:"required"`
	Email string `json:"email" validate:"required,email"`
}

// ChipID is a microchip number, sent as hex text.
type ChipID [4]byte

func (c ChipID) MarshalText() ([]byte, error) { return []byte(hex.EncodeToString(c[:])), nil }

func (c *ChipID) UnmarshalText(b []byte) error {
	_, err := hex.Decode(c[:], b)
	return err
}

// Date is a calendar date, sent as YYYY-MM-DD.
type Date struct{ Y, M, D int }

func (d Date) MarshalJSON() ([]byte, error) {
	return []byte(fmt.Sprintf("%q", fmt.Sprintf("%04d-%02d-%02d", d.Y, d.M, d.D))), nil
}

func (d *Date) UnmarshalJSON(b []byte) error {
	_, err := fmt.Sscanf(string(b), `"%04d-%02d-%02d"`, &d.Y, &d.M, &d.D)
	return err
}

// NewPet is the body for creating or replacing a pet.
type NewPet struct {
	Name    string   `json:"name" validate:"required" example:"Rex"`
	Species Species  `json:"species" validate:"required"`
	Tags    []string `json:"tags,omitempty"`
}

// PetList is a page of pets.
type PetList struct {
	Items []Pet `json:"items" validate:"required"`
	Total int   `json:"total" validate:"required"`
}

// PetCard is the JSON form of a pet's card.
type PetCard struct {
	Title string   `json:"title" validate:"required"`
	Lines []string `json:"lines"`
}
