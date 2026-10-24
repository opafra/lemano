// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"unicode/utf8"
)

// Marshal encodes v with encoding/json and returns the canonical form of
// the result, so a Go value always gives the same bytes whatever the order
// of its map entries or the version of the Go standard library.
//
// encoding/json repairs two things that would otherwise let different
// values share a hash, so Marshal refuses them first: a string that is not
// valid UTF-8 (encoding/json writes U+FFFD in its place) gives
// [ErrInvalidUTF8], and an integer beyond [MaxSafeInteger] in magnitude
// gives [ErrNumber]. Carry such values as strings. Values that encode
// themselves through json.Marshaler or encoding.TextMarshaler are not
// inspected; the text they produce goes through the rules of [Transform].
// Other encoding errors, such as NaN or an unsupported type, are returned
// as encoding/json reports them.
func Marshal(v any) ([]byte, error) {
	if err := checkValue(reflect.ValueOf(v), 0, 0); err != nil {
		return nil, err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode value: %w", err)
	}
	return Transform(data)
}

var (
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

// selfEncoding reports whether encoding/json hands the value to its own
// encoder, so that walking its fields would check something that is never
// written.
func selfEncoding(t reflect.Type) bool {
	for _, m := range []reflect.Type{jsonMarshalerType, textMarshalerType} {
		if t.Implements(m) || reflect.PointerTo(t).Implements(m) {
			return true
		}
	}
	return false
}

// checkValue walks v the way encoding/json will encode it and rejects what
// Marshal refuses. depth is the number of arrays and objects entered, as
// the depth of the JSON text will be, and is capped at MaxDepth. hops counts
// the pointers and interfaces crossed since the last container, and is
// capped too, so that a pointer that leads back to itself ends the walk
// instead of looping: encoding/json would notice only after a thousand
// levels.
func checkValue(v reflect.Value, depth, hops int) error {
	if !v.IsValid() {
		return nil
	}
	if selfEncoding(v.Type()) {
		return nil
	}
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) {
			return ErrInvalidUTF8
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if n := v.Int(); n > MaxSafeInteger || n < -MaxSafeInteger {
			return ErrNumber
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if v.Uint() > MaxSafeInteger {
			return ErrNumber
		}
	case reflect.Pointer, reflect.Interface:
		if hops >= MaxDepth {
			return ErrTooDeep
		}
		return checkValue(v.Elem(), depth, hops+1)
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return nil // bytes are written as base64 or as small numbers
		}
		if depth >= MaxDepth {
			return ErrTooDeep
		}
		for i := range v.Len() {
			if err := checkValue(v.Index(i), depth+1, 0); err != nil {
				return err
			}
		}
	case reflect.Map:
		if depth >= MaxDepth {
			return ErrTooDeep
		}
		iter := v.MapRange()
		for iter.Next() {
			if err := checkValue(iter.Key(), depth+1, 0); err != nil {
				return err
			}
			if err := checkValue(iter.Value(), depth+1, 0); err != nil {
				return err
			}
		}
	case reflect.Struct:
		if depth >= MaxDepth {
			return ErrTooDeep
		}
		return checkStruct(v, depth+1)
	}
	return nil
}

// checkStruct checks the fields encoding/json would write: the exported
// ones, and those of embedded structs, except where the tag says "-".
func checkStruct(v reflect.Value, depth int) error {
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Tag.Get("json") == "-" {
			continue
		}
		if !f.IsExported() && (!f.Anonymous || f.Type.Kind() != reflect.Struct) {
			continue
		}
		if err := checkValue(v.Field(i), depth, 0); err != nil {
			return err
		}
	}
	return nil
}
