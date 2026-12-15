// Package api has one type per encoding/json rule that unswag follows. The
// test validates real encoding/json output against the generated schemas.
package api

import (
	"math/big"
	"net"
	"net/http"
	"time"

	"example.com/jsonrules/shadow"
	_ "example.com/jsonrules/v2/model"
)

//	@title		JSON rules
//	@version	1

// Tree is a recursive map, a component with a $ref to itself.
type Tree map[string]Tree

// List is a recursive slice.
type List []List

// Inner is embedded two levels down.
type Inner struct {
	X string `json:"x"`
}

// A embeds Inner.
type A struct{ Inner }

// B has an X at a shallower depth than Inner's.
type B struct {
	X int `json:"x"`
}

// Deep promotes x from B (depth 1), not from Inner (depth 2).
type Deep struct {
	A
	B
}

// C1 and C2 both have y at the same depth.
type C1 struct {
	Y string `json:"y"`
}

// C2 has y too.
type C2 struct {
	Y string `json:"y"`
}

// Ambiguous drops y, as encoding/json does.
type Ambiguous struct {
	C1
	C2
}

// Base has a required id.
type Base struct {
	ID int `json:"id" validate:"required"`
}

// Shadow's own id (a string, not required) hides Base's.
type Shadow struct {
	Base
	ID string `json:"id"`
}

// PtrText has MarshalText on the pointer receiver only.
type PtrText struct {
	A string
}

// MarshalText is only used when the value is addressable.
func (p *PtrText) MarshalText() ([]byte, error) { return []byte("text"), nil }

type hidden int

// Dashes uses the "-," form, which names a field "-".
type Dashes struct {
	Dash string `json:"-,"`
	Skip string `json:"-"`
}

// ValText has a value-receiver MarshalText.
type ValText struct{ V string }

// MarshalText makes ValText a string.
func (v ValText) MarshalText() ([]byte, error) { return []byte("vt"), nil }

// TextEmbed promotes ValText's MarshalText, so it is a string too.
type TextEmbed struct{ ValText }

// Stamp promotes time.Time's MarshalJSON.
type Stamp struct{ time.Time }

// IPish is a byte slice with MarshalText: a nil value encodes as "", not null.
type IPish []byte

// MarshalText encodes the bytes as text.
func (ip IPish) MarshalText() ([]byte, error) { return []byte(string(ip)), nil }

// BigEnum has a constant above MaxInt64.
type BigEnum uint64

const (
	BigOne  BigEnum = 1
	BigHigh BigEnum = 1 << 63
)

// MyTime is a defined type over time.Time: it inherits no methods, so it
// encodes time.Time's (unexported) fields, that is {}.
type MyTime time.Time

// DerivedText is defined over ValText and does not inherit MarshalText.
type DerivedText ValText

// Both has MarshalJSON and MarshalText; encoding/json uses MarshalJSON.
type Both struct {
	X int `json:"x"`
}

// MarshalJSON writes the fields.
func (b Both) MarshalJSON() ([]byte, error) { return []byte(`{"x":1}`), nil }

// MarshalText would make a string, but MarshalJSON wins.
func (b Both) MarshalText() ([]byte, error) { return []byte("both"), nil }

// TwoLevels promotes time.Time's MarshalJSON through Stamp.
type TwoLevels struct{ Stamp }

// TimeAlias is time.Time under another name.
type TimeAlias = time.Time

// AliasEmbed promotes MarshalJSON through an alias.
type AliasEmbed struct{ TimeAlias }

// PtrEmbed embeds PtrText by value; its pointer-receiver MarshalText is not
// in the value's method set, so PtrText's fields are promoted.
type PtrEmbed struct{ PtrText }

// T1 and T2 both marshal; embedding both promotes neither method.
type T1 struct {
	A int `json:"a"`
}

// MarshalJSON for T1.
func (T1) MarshalJSON() ([]byte, error) { return []byte(`1`), nil }

// T2 marshals too.
type T2 struct {
	B int `json:"b"`
}

// MarshalJSON for T2.
func (T2) MarshalJSON() ([]byte, error) { return []byte(`2`), nil }

// TwoMarshalers gets the fields of both.
type TwoMarshalers struct {
	T1
	T2
}

// Base2 is a defined struct type; embedding it promotes its fields.
type Base2 Base

// DefinedEmbed embeds Base2.
type DefinedEmbed struct {
	Base2
	Name string `json:"name"`
}

// MyByte has kind uint8: a slice of it is base64.
type MyByte byte

// Mid, Left and Right reach ValText by two paths.
type Mid struct{ ValText }

// Left embeds Mid.
type Left struct{ Mid }

// Right embeds Mid too.
type Right struct{ Mid }

// Diamond reaches ValText's MarshalText by two paths at one depth, so the
// method is ambiguous and not promoted. V is kept: encoding/json explores
// Mid once and duplicates only Mid's own fields.
type Diamond struct {
	Left
	Right
	Z int `json:"z"`
}

// TextOverJSON declares MarshalText and promotes Both's MarshalJSON, which
// encoding/json prefers.
type TextOverJSON struct{ Both }

// MarshalText is not used: MarshalJSON is checked first.
func (TextOverJSON) MarshalText() ([]byte, error) { return []byte("t"), nil }

// PtrShadow's pointer-receiver MarshalText hides ValText's, so a value of
// it has no MarshalText and encodes its fields.
type PtrShadow struct{ ValText }

// MarshalText is only in the method set of *PtrShadow.
func (*PtrShadow) MarshalText() ([]byte, error) { return []byte("p"), nil }

// TextByte has kind uint8 and MarshalText: a slice of it is an array of
// strings, not base64.
type TextByte byte

// MarshalText makes each element a string.
func (TextByte) MarshalText() ([]byte, error) { return []byte("b"), nil }

// PlainByte is defined over TextByte and has no methods: a slice of it is
// base64.
type PlainByte TextByte

// Level has a constant declared through an alias.
type Level string

// LevelAlias is Level under another name.
type LevelAlias = Level

const (
	LevelLow  Level      = "low"
	LevelHigh LevelAlias = "high"
)

// Coded is an integer that encodes itself as a string.
type Coded int

// CodedA is 1, written as "a".
const CodedA Coded = 1

// MarshalJSON writes a string, so the schema cannot list integers.
func (Coded) MarshalJSON() ([]byte, error) { return []byte(`"a"`), nil }

// NumJSON writes a number itself, so ",string" does not quote it.
type NumJSON int

// MarshalJSON writes 42.
func (NumJSON) MarshalJSON() ([]byte, error) { return []byte(`42`), nil }

// PtrNum has a pointer-receiver MarshalJSON: ",string" quotes a value of it,
// and the method writes a pointer to it.
type PtrNum int

// MarshalJSON writes 43.
func (*PtrNum) MarshalJSON() ([]byte, error) { return []byte(`43`), nil }

// Seven has kind uint8; its MarshalText is declared through an alias.
type Seven byte

// SevenAlias is Seven.
type SevenAlias = Seven

// MarshalText belongs to Seven: a method on an alias is a method of its
// target.
func (SevenAlias) MarshalText() ([]byte, error) { return []byte("seven"), nil }

// Flat is embedded with json:",embed".
type Flat struct {
	F int `json:"f"`
}

// ByteAlias is byte under another name: a slice of it is base64.
type ByteAlias = byte

// file is a package type named like swag's file primitive, which keeps its
// meaning in annotations.
type file struct{}

// Level is a form field type.
type FormLevel string

const (
	FormLow  FormLevel = "low"
	FormHigh FormLevel = "high"
)

// FormIn is a form body with nullable enum fields.
type FormIn struct {
	Level  *FormLevel   `json:"level"`
	Levels []*FormLevel `json:"levels"`
}

// NilEmbedHolder promotes inner through an embedded pointer, which
// encoding/json skips when it is nil, so inner is not always written; own is.
type NilEmbedHolder struct {
	*NilInner
	Own string `json:"own"`
}

// NilInner is embedded by pointer in NilEmbedHolder.
type NilInner struct {
	Inner string `json:"inner"`
}

// All reaches every case.
type All struct {
	hidden
	Tree      Tree              `json:"tree"`
	List      List              `json:"list"`
	NilSlice  []string          `json:"nilSlice"`
	NilMap    map[string]int    `json:"nilMap"`
	Omitted   []string          `json:"omitted,omitempty"`
	Bytes     [4]byte           `json:"bytes"`
	Blob      []byte            `json:"blob"`
	Deep      Deep              `json:"deep"`
	Ambiguous Ambiguous         `json:"ambiguous"`
	Shadow    Shadow            `json:"shadow"`
	Value     PtrText           `json:"value"`
	Pointer   *PtrText          `json:"pointer"`
	Dashes    Dashes            `json:"dashes"`
	Labels    map[string]string `json:"labels,omitzero"`

	NullEnum *string   `json:"nullEnum" enums:"a,b"`
	ArrEnum  []string  `json:"arrEnum,omitempty" enums:"a,b"`
	ArrEx    []int     `json:"arrEx,omitempty" example:"1,2" default:"3"`
	Elems    []PtrText `json:"elems"`
	Embedded TextEmbed `json:"embedded"`
	Stamp    Stamp     `json:"stamp"`
	StrInt   int       `json:"strInt,string"`
	StrSlice []int     `json:"strSlice,string"`
	Err      error     `json:"err"`
	BigV     big.Int   `json:"bigV"`
	BigP     *big.Int  `json:"bigP"`
	Addr     IPish     `json:"addr"`
	U32      uint32    `json:"u32"`
	U64      uint64    `json:"u64"`
	Big      BigEnum   `json:"big,omitempty"`

	MyTime        MyTime        `json:"myTime"`
	DerivedText   DerivedText   `json:"derivedText"`
	Both          Both          `json:"both"`
	TwoLevels     TwoLevels     `json:"twoLevels"`
	AliasEmbed    AliasEmbed    `json:"aliasEmbed"`
	PtrEmbed      PtrEmbed      `json:"ptrEmbed"`
	TwoMarshalers TwoMarshalers `json:"twoMarshalers"`
	DefinedEmbed  DefinedEmbed  `json:"definedEmbed"`
	MyBytes       []MyByte      `json:"myBytes"`
	StrTime       time.Time     `json:"strTime,string"`

	Diamond      Diamond      `json:"diamond"`
	TextOverJSON TextOverJSON `json:"textOverJSON"`
	PtrShadow    PtrShadow    `json:"ptrShadow"`
	TextBytes    []TextByte   `json:"textBytes"`
	PlainBytes   []PlainByte  `json:"plainBytes"`
	ArrPtr       *[2]PtrText  `json:"arrPtr"`
	Level        Level        `json:"level,omitempty"`
	Coded        Coded        `json:"coded"`
	BigDefault   uint64       `json:"bigDefault,omitempty" default:"9223372036854775808"`
	Quoted       string       `json:"quoted,omitempty" validate:"omitempty,oneof='a b' c"`
	Amp          string       `json:"a&b,omitempty"`

	Num        NumJSON        `json:"num,string"`
	NumP       *NumJSON       `json:"numP,string"`
	PtrNum     PtrNum         `json:"ptrNum,string"`
	PtrNumP    *PtrNum        `json:"ptrNumP,string"`
	Seven      Seven          `json:"seven"`
	NilEmbed   NilEmbedHolder `json:"nilEmbed"`
	Sevens     []Seven        `json:"sevens"`
	SevenAlias []SevenAlias   `json:"sevenAlias"`
	Flattened  Flat           `json:",embed"`
	Bound      string         `json:"bound,omitempty" binding:"omitempty,oneof=x y"`
	Shadowed   shadow.Holder  `json:"shadowed"`
	AliasBytes []ByteAlias    `json:"aliasBytes"`
	PtrSlice   *[]string      `json:"ptrSlice,omitempty"`
	IP         net.IP         `json:"ip,omitempty"`
}

// Get godoc
//
//	@Param		tags	query		[]string		false	"Constraints apply to each tag"	minlength(2)	enums(ab,cd)
//	@Param		m		query		map[string]int	false	"And to each value"				maximum(9)
//	@Success	200		{object}	All
//	@Router		/ [get]
func Get(w http.ResponseWriter, r *http.Request) {}

// Forms godoc
//
//	@Accept		x-www-form-urlencoded
//	@Param		form	body		FormIn		true	"Nullable enum fields"
//	@Success	201		{object}	model.Thing	"Resolved through the blank import"
//	@Router		/forms [post]
func Forms(w http.ResponseWriter, r *http.Request) {}

// Files godoc
//
//	@Param		many	formData	[]file	false	"Files, despite the package's file type"
//	@Success	204
//	@Router		/files [post]
func Files(w http.ResponseWriter, r *http.Request) {}

var _ file
