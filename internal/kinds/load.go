// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	yaml "go.yaml.in/yaml/v3"

	builtin "github.com/opafra/lemano/kinds"
	"github.com/opafra/lemano/schemas"
)

// Format is the version of the kind contract this engine reads.
const Format = 1

// HelpersFile is the shell library placed in front of every step.
const HelpersFile = "helpers.sh"

// Order lists the kinds in the order a pass reads them. A built-in kind
// must be named here.
var Order = []string{
	"Package", "File", "Checkout", "ContainerMount", "Service", "User", "Group", "SshAuthorizedKey",
	"SudoRule", "Cron", "FirewallRule", "Sysctl", "Mount", "Swap",
}

// maxFileSize bounds each file of a kind; the built-in ones are a few KiB.
const maxFileSize = 1 << 20

// Kind is one loaded script kind.
type Kind struct {
	// Name is the kind's name, for example "Sysctl".
	Name string
	// Version is the kind's semantic version, recorded in every object
	// record as kindVersion.
	Version string
	// Family is the family of targets the kind applies to.
	Family string
	// Description says what one resource of the kind is.
	Description string
	// Identity lists the fields that name a resource, joined with '/'
	// to form its identity.
	Identity []string
	// Volatile lists the status fields that are never stored.
	Volatile []string
	// Sensitive lists the paths of the status fields whose values are
	// stored only as keyed hashes (see SealSensitive).
	Sensitive []string
	// Kept lists the sensitive paths whose text is also kept, encrypted,
	// by whoever stores the record (see SealSensitive).
	Kept []string
	// KeyedIdentity is the last identity field when the step sends it as
	// the SHA-256 of sensitive text (see KeyIdentity); empty otherwise.
	KeyedIdentity string
	// ReadFrom is the field that holds the path of the file each object
	// is read from (see Source); empty when the kind does not say.
	ReadFrom string
	// Adapters holds what the kind needs on each family ("any", "debian",
	// "rhel").
	Adapters map[string]Adapter
	// EffectiveRead is the command that reads a resource's effective
	// value, if the kind has one.
	EffectiveRead string
	// Safety holds the kind's safety defaults. They are recorded, not
	// used yet.
	Safety Safety
	// Conditions are the named states an object of the kind can be in,
	// computed from its status when it is shown.
	Conditions []Condition
	// Notes are remarks about an object, computed the same way.
	Notes []Note
	// ReadScript is the kind's read step, read.sh.
	ReadScript string
	// Dir is the kind's folder.
	Dir string

	schema        *jsonschema.Schema
	status        fieldType
	spec          []SpecField
	groupDefaults []GroupDefault
}

// Adapter is what a kind needs on one family.
type Adapter struct {
	// Needs lists the commands that must exist on the host.
	Needs []string
	// Settings holds the adapter's other values, such as a drop-in
	// directory.
	Settings map[string]any
}

// Safety holds a kind's safety defaults.
type Safety struct {
	Heal    bool `json:"heal"`
	Delete  bool `json:"delete"`
	NeedsVM bool `json:"needsVM"`
}

// Set is a loaded set of kinds, in Order.
type Set struct {
	kinds   []*Kind
	byName  map[string]*Kind
	helpers string
}

// All returns the kinds in the order a pass reads them.
func (s *Set) All() []*Kind { return slices.Clone(s.kinds) }

// Get returns the named kind.
func (s *Set) Get(name string) (*Kind, bool) {
	k, ok := s.byName[name]
	return k, ok
}

// Names returns the names of the kinds, in order.
func (s *Set) Names() []string {
	out := make([]string, len(s.kinds))
	for i, k := range s.kinds {
		out[i] = k.Name
	}
	return out
}

// Helpers returns the shell helper library.
func (s *Set) Helpers() string { return s.helpers }

// Builtin returns the kinds shipped in the binary, loaded and checked once.
var Builtin = sync.OnceValues(func() (*Set, error) {
	return Load(builtin.FS)
})

// Load reads and checks every kind in fsys: helpers.sh at the root and
// one folder per kind. Every problem found is reported, not only the
// first.
func Load(fsys fs.FS) (*Set, error) {
	declSchema, err := kindSchema()
	if err != nil {
		return nil, err
	}
	helpers, err := readFile(fsys, HelpersFile)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("list kinds: %w", err)
	}
	set := &Set{byName: map[string]*Kind{}, helpers: string(helpers)}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		k, err := loadKind(fsys, e.Name(), declSchema)
		if err != nil {
			errs = append(errs, fmt.Errorf("kind %s: %w", e.Name(), err))
			continue
		}
		if _, dup := set.byName[k.Name]; dup {
			errs = append(errs, fmt.Errorf("kind %s: declared twice", k.Name))
			continue
		}
		set.byName[k.Name] = k
	}
	for _, name := range Order {
		if k, ok := set.byName[name]; ok {
			set.kinds = append(set.kinds, k)
		}
	}
	for name := range set.byName {
		if !slices.Contains(Order, name) {
			errs = append(errs, fmt.Errorf("kind %s: not in the reading order", name))
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("load kinds: %w", errors.Join(errs...))
	}
	return set, nil
}

// declaration is kind.yaml as decoded after validation.
type declaration struct {
	Format      int                       `json:"format"`
	Kind        string                    `json:"kind"`
	Version     string                    `json:"version"`
	Family      string                    `json:"family"`
	Description string                    `json:"description"`
	Identity    []string                  `json:"identity"`
	Keyed       string                    `json:"keyedIdentity"`
	ReadFrom    string                    `json:"readFrom"`
	GroupDefs   map[string]any            `json:"groupDefaults"`
	Fields      declaredFields            `json:"fields"`
	Adapters    map[string]map[string]any `json:"adapters"`
	Effective   string                    `json:"effectiveRead"`
	Safety      Safety                    `json:"safety"`
	Conditions  []declaredCondition       `json:"conditions"`
	Notes       []declaredNote            `json:"notes"`
}

// declaredCondition is one entry of conditions in kind.yaml.
type declaredCondition struct {
	Name string `json:"name"`
	When string `json:"when"`
}

// declaredNote is one entry of notes in kind.yaml.
type declaredNote struct {
	When string `json:"when"`
	Text string `json:"text"`
}

// declaredFields is the fields part of kind.yaml.
type declaredFields struct {
	Volatile  []string `json:"volatile"`
	Sensitive []string `json:"sensitive"`
	Kept      []string `json:"kept"`
}

func loadKind(fsys fs.FS, dir string, declSchema *jsonschema.Schema) (*Kind, error) {
	raw, err := readFile(fsys, path.Join(dir, "kind.yaml"))
	if err != nil {
		return nil, err
	}
	var tree any
	if err := yaml.Unmarshal(raw, &tree); err != nil {
		return nil, fmt.Errorf("kind.yaml: %w", err)
	}
	asJSON, err := json.Marshal(tree)
	if err != nil {
		return nil, fmt.Errorf("kind.yaml: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(asJSON))
	if err != nil {
		return nil, fmt.Errorf("kind.yaml: %w", err)
	}
	// The format is checked first, so a declaration for another contract
	// version says so rather than listing every difference.
	if m, ok := inst.(map[string]any); ok {
		if f, ok := m["format"]; ok && fmt.Sprint(f) != fmt.Sprint(Format) {
			return nil, fmt.Errorf("kind.yaml: contract format %v, this engine reads format %d", f, Format)
		}
	}
	if err := declSchema.Validate(inst); err != nil {
		return nil, fmt.Errorf("kind.yaml does not match the contract: %s", describe(err))
	}
	var d declaration
	if err := json.Unmarshal(asJSON, &d); err != nil {
		return nil, fmt.Errorf("kind.yaml: %w", err)
	}
	if dir != strings.ToLower(d.Kind) {
		return nil, fmt.Errorf("folder %s holds kind %s; the folder must be %s", dir, d.Kind, strings.ToLower(d.Kind))
	}

	schemaText, err := readFile(fsys, path.Join(dir, "schema.json"))
	if err != nil {
		return nil, err
	}
	sch, status, err := compileKindSchema(d.Kind, schemaText)
	if err != nil {
		return nil, err
	}
	spec, err := readSpecFields(schemaText)
	if err != nil {
		return nil, fmt.Errorf("schema.json: %w", err)
	}
	for _, v := range d.Fields.Volatile {
		if _, ok := status.props[v]; !ok {
			return nil, fmt.Errorf("volatile field %s is not a status field of schema.json", v)
		}
	}
	for _, p := range d.Fields.Sensitive {
		if err := checkSensitive(p, status, d.Fields.Volatile, d.Identity); err != nil {
			return nil, err
		}
	}
	for _, p := range d.Fields.Kept {
		if !slices.Contains(d.Fields.Sensitive, p) {
			return nil, fmt.Errorf("kept field %s is not one of the sensitive fields", p)
		}
	}
	if d.Keyed != "" && d.Keyed != d.Identity[len(d.Identity)-1] {
		return nil, fmt.Errorf("keyedIdentity %s must be the last identity field", d.Keyed)
	}
	if err := checkReadFrom(d.ReadFrom, d.Identity, status, d.Fields.Volatile, d.Fields.Sensitive); err != nil {
		return nil, err
	}
	conditions, notes, err := compileExpressions(d, status)
	if err != nil {
		return nil, err
	}
	script, err := readFile(fsys, path.Join(dir, "read.sh"))
	if err != nil {
		return nil, err
	}
	if bytes.Contains(script, []byte("\r")) {
		return nil, errors.New("read.sh has carriage returns; sh would fail on the host")
	}

	k := &Kind{
		Name: d.Kind, Version: d.Version, Family: d.Family, Description: d.Description,
		Identity: d.Identity, Volatile: d.Fields.Volatile, Sensitive: d.Fields.Sensitive, Kept: d.Fields.Kept, KeyedIdentity: d.Keyed, EffectiveRead: d.Effective,
		ReadFrom: d.ReadFrom, Safety: d.Safety, Conditions: conditions, Notes: notes, ReadScript: string(script), Dir: dir,
		Adapters: map[string]Adapter{}, schema: sch, status: status, spec: spec,
	}
	if k.groupDefaults, err = checkGroupDefaults(k, d.GroupDefs); err != nil {
		return nil, err
	}
	for name, a := range d.Adapters {
		ad := Adapter{Settings: map[string]any{}}
		for key, v := range a {
			if key == "needs" {
				list, _ := v.([]any)
				for _, n := range list {
					if s, ok := n.(string); ok {
						ad.Needs = append(ad.Needs, s)
					}
				}
				continue
			}
			ad.Settings[key] = v
		}
		k.Adapters[name] = ad
	}
	return k, nil
}

func readFile(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()
	var buf bytes.Buffer
	n, err := buf.ReadFrom(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if n > maxFileSize {
		return nil, fmt.Errorf("read %s: larger than %d bytes", name, maxFileSize)
	}
	return buf.Bytes(), nil
}

const kindSchemaURL = "https://lemano.dev/schemas/kind.json"

// kindSchema compiles schemas/kind.json, the contract's own schema.
var kindSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	b, err := schemas.FS.ReadFile("kind.json")
	if err != nil {
		return nil, fmt.Errorf("read kind.json: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("parse kind.json: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	if err := c.AddResource(kindSchemaURL, doc); err != nil {
		return nil, fmt.Errorf("load kind.json: %w", err)
	}
	return c.Compile(kindSchemaURL)
})

// compileKindSchema compiles a kind's schema.json as JSON Schema 2020-12,
// with no access to other documents, and reads the types of its status
// fields.
func compileKindSchema(kind string, text []byte) (*jsonschema.Schema, fieldType, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(text))
	if err != nil {
		return nil, fieldType{}, fmt.Errorf("schema.json: %w", err)
	}
	m, ok := doc.(map[string]any)
	if !ok {
		return nil, fieldType{}, errors.New("schema.json is not a JSON object")
	}
	if m["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		return nil, fieldType{}, errors.New("schema.json must declare $schema https://json-schema.org/draft/2020-12/schema")
	}
	url := "https://lemano.dev/kinds/" + strings.ToLower(kind) + "/schema.json"
	if id, ok := m["$id"]; ok && id != url {
		return nil, fieldType{}, fmt.Errorf("schema.json $id is %v, want %s", id, url)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	c.UseLoader(noLoader{})
	if err := c.AddResource(url, doc); err != nil {
		return nil, fieldType{}, fmt.Errorf("schema.json: %w", err)
	}
	sch, err := c.Compile(url)
	if err != nil {
		return nil, fieldType{}, fmt.Errorf("schema.json: %w", err)
	}
	props, _ := m["properties"].(map[string]any)
	statusSchema, ok := props["status"].(map[string]any)
	if !ok {
		return nil, fieldType{}, errors.New("schema.json has no properties.status")
	}
	st := typeOf(statusSchema)
	if st.kind != "object" {
		return nil, fieldType{}, errors.New("schema.json: status must be of type object")
	}
	return sch, st, nil
}

// noLoader refuses every external reference: a kind's schema stands alone.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("schema.json refers to %s; a kind's schema must not load other documents", url)
}

// describe lists where a validation failed, without values.
func describe(err error) string {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return err.Error()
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
	slices.Sort(where)
	return strings.Join(slices.Compact(where), ", ")
}
