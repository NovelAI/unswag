// Command sample prints encoding/json output for zero and populated values
// of api.All, one JSON document per line. It marshals values, not pointers:
// slopapi documents a pointer-receiver MarshalText as applying only through
// a pointer, which is what json.Marshal of a value does.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"

	"example.com/jsonrules/api"
)

func main() {
	full := api.All{
		Tree:     api.Tree{"a": {"b": nil}},
		List:     api.List{{}, nil},
		NilSlice: []string{"x"},
		NilMap:   map[string]int{"k": 1},
		Omitted:  []string{"y"},
		Bytes:    [4]byte{1, 2, 3, 4},
		Blob:     []byte("hi"),
		Shadow:   api.Shadow{ID: "s"},
		Pointer:  &api.PtrText{},
		Dashes:   api.Dashes{Dash: "d", Skip: "s"},
		Labels:   map[string]string{"l": "v"},
		NullEnum: &[]string{"a"}[0],
		ArrEnum:  []string{"b", "a"},
		ArrEx:    []int{1},
		Elems:    []api.PtrText{{A: "x"}},
		StrInt:   5,
		StrSlice: []int{1, 2},
		Err:      errors.New("boom"),
		BigP:     big.NewInt(7),
		Addr:     api.IPish("1.2.3.4"),
		U32:      3_000_000_000,
		U64:      1 << 63,
		Big:      api.BigHigh,
		MyBytes:  []api.MyByte{1, 2},

		TextBytes:  []api.TextByte{1},
		PlainBytes: []api.PlainByte{1, 2},
		ArrPtr:     &[2]api.PtrText{},
		Level:      api.LevelHigh,
		BigDefault: 1 << 63,
		Quoted:     "a b",
		NumP:       new(api.NumJSON),
		PtrNumP:    new(api.PtrNum),
		Sevens:     []api.Seven{7},
		SevenAlias: []api.SevenAlias{7},
		Bound:      "x",
		AliasBytes: []api.ByteAlias("hi"),
		PtrSlice:   new([]string),
	}
	for _, v := range []any{api.All{}, full} {
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		fmt.Println(string(b))
	}
}
