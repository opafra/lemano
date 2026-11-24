// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// SpecField is one declared field of a kind: a property of spec in its
// schema.json.
type SpecField struct {
	Name string
	// Default is the value the field has when a declaration leaves it
	// out; meaningful only when HasDefault is true.
	Default any
	// HasDefault is true when the schema gives a default (which may be
	// false or zero).
	HasDefault bool
}

// SpecFields returns the declared fields of the kind in the order its
// schema.json lists them.
func (k *Kind) SpecFields() []SpecField { return k.spec }

// SpecField returns the named declared field.
func (k *Kind) SpecField(name string) (SpecField, bool) {
	for _, f := range k.spec {
		if f.Name == name {
			return f, true
		}
	}
	return SpecField{}, false
}

// ValidateSpec checks a declaration's spec against the kind's schema.json.
// The error names the failing locations and keywords, never the values.
func (k *Kind) ValidateSpec(spec map[string]any) error {
	err := k.schema.Validate(map[string]any{"spec": jsonValue(spec)})
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return errors.New("spec does not match schema.json")
	}
	return errors.New("spec does not match schema.json at " + describe(err))
}

// readSpecFields reads the properties of spec in the order the schema
// text lists them, which a decoded map would lose.
func readSpecFields(text []byte) ([]SpecField, error) {
	dec := json.NewDecoder(bytes.NewReader(text))
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	// Walk the members of the root, then those of properties, down to
	// spec's own properties.
	if !findMember(dec, "properties") {
		return nil, nil
	}
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	if !findMember(dec, "spec") {
		return nil, nil
	}
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	if !findMember(dec, "properties") {
		return nil, nil
	}
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	var out []SpecField
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var prop struct {
			Default *json.RawMessage `json:"default"`
		}
		if err := dec.Decode(&prop); err != nil {
			return nil, err
		}
		f := SpecField{Name: name.(string)}
		if prop.Default != nil {
			f.HasDefault = true
			if err := json.Unmarshal(*prop.Default, &f.Default); err != nil {
				return nil, fmt.Errorf("spec.%s default: %w", f.Name, err)
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// findMember advances the decoder, inside an object, to the value of the
// member called name, skipping the others; false when there is none.
func findMember(dec *json.Decoder, name string) bool {
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false
		}
		if key == name {
			return true
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return false
		}
	}
	return false
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := t.(json.Delim); !ok || d != want {
		return fmt.Errorf("expected %q", want)
	}
	return nil
}
