// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/schemas"
)

const (
	documentSchemaFile = "discovery-document.json"
	documentSchemaURL  = "https://lemano.dev/schemas/discovery-document.json"
)

// documentSchema compiles schemas/discovery-document.json once. The
// compiled schema is read-only and safe for concurrent use.
var documentSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	b, err := schemas.FS.ReadFile(documentSchemaFile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", documentSchemaFile, err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", documentSchemaFile, err)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	if err := c.AddResource(documentSchemaURL, doc); err != nil {
		return nil, fmt.Errorf("load %s: %w", documentSchemaFile, err)
	}
	return c.Compile(documentSchemaURL)
})

// validateDocument checks a discovery document against its JSON Schema
// before anything from it is stored. The error names the failing
// locations and keywords, never the values, which come from the host.
func validateDocument(d *discovery.Document) error {
	sch, err := documentSchema()
	if err != nil {
		return err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("encode discovery document: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("decode discovery document: %w", err)
	}
	err = sch.Validate(inst)
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return fmt.Errorf("validate discovery document: %w", err)
	}
	var where []string
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			where = append(where, "/"+strings.Join(e.InstanceLocation, "/")+" ("+strings.Join(e.ErrorKind.KeywordPath(), "/")+")")
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	return fmt.Errorf("the discovery document does not match its schema at %s", strings.Join(where, ", "))
}
