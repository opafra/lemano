// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	yaml "go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/files"
)

// Limits on what one file may cost to read.
const (
	// MaxFileSize is the largest target file accepted, in bytes. A file of
	// a thousand targets is well under it; anything bigger is a mistake or
	// an attack.
	MaxFileSize = 1 << 20
	// MaxDocuments is the most YAML documents one file may hold.
	MaxDocuments = 1000
)

// Parse reads the target documents in data, the content of file. file is
// used in error messages and to resolve relative file: credential paths
// against its directory; nothing is read from it.
//
// Documents that are not in the lemano.dev group are skipped. Parse
// returns [Errors] when anything in the file is wrong, so a user sees every
// problem at once, and no targets then.
func Parse(file string, data []byte) ([]Target, error) {
	sch, err := targetSchema()
	if err != nil {
		return nil, fmt.Errorf("load the target schema: %w", err)
	}
	dir, err := filepath.Abs(filepath.Dir(file))
	if err != nil {
		return nil, fmt.Errorf("resolve the directory of %s: %w", file, err)
	}
	if len(data) > MaxFileSize {
		return nil, Errors{{File: file, Message: fmt.Sprintf("file is larger than %d bytes", MaxFileSize)}}
	}

	var (
		targets []Target
		errs    Errors
		names   = map[string]Target{}
	)
	generated := IsGenerated(data)
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for i := 0; ; i++ {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			if !errors.Is(err, io.EOF) {
				errs = append(errs, syntaxError(file, err))
			}
			break
		}
		if i >= MaxDocuments {
			errs = append(errs, &Error{File: file, Line: doc.Line, Message: fmt.Sprintf("file has more than %d documents", MaxDocuments)})
			break
		}
		t, docErrs := readDocument(file, dir, generated, sch, &doc)
		errs = append(errs, docErrs...)
		if t == nil {
			continue
		}
		if prev, dup := names[t.Name]; dup {
			errs = append(errs, duplicateError(prev, *t))
			continue
		}
		names[t.Name] = *t
		targets = append(targets, *t)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return targets, nil
}

// duplicateError says where a target name was first declared, naming both
// files, as the second declaration is the one to change.
func duplicateError(first, second Target) *Error {
	return &Error{
		File:    second.File,
		Line:    second.Line,
		Column:  1,
		Path:    "metadata.name",
		Message: fmt.Sprintf("target %q is already declared in %s:%d", second.Name, first.File, first.Line),
	}
}

var yamlSyntax = regexp.MustCompile(`(?s)^yaml: (?:line (\d+): )?(.*)$`)

// syntaxError turns the YAML parser's error into an Error with a line.
func syntaxError(file string, err error) *Error {
	e := &Error{File: file, Message: "invalid YAML"}
	m := yamlSyntax.FindStringSubmatch(err.Error())
	if m == nil {
		return e
	}
	if m[1] != "" {
		e.Line, _ = strconv.Atoi(m[1])
	}
	if msg := strings.TrimSpace(m[2]); msg != "" {
		e.Message = truncate("invalid YAML: "+msg, maxMessage)
	}
	return e
}

// readDocument reads one YAML document, from a file that a command
// generated when generated is set (only those may use the labels of
// reserved names, see [ReservedLabel]). It returns nil and no errors for a
// document that is not Lemano's.
func readDocument(file, dir string, generated bool, sch *jsonschema.Schema, doc *yaml.Node) (*Target, []*Error) {
	root := doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil, nil
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil, nil
	}
	apiVersion, ok := scalarField(root, "apiVersion")
	if !ok {
		return nil, nil
	}
	if group, _, hasSlash := strings.Cut(apiVersion.Value, "/"); !hasSlash || group != Group {
		return nil, nil
	}

	// From here the document is addressed to Lemano.
	at := func(n *yaml.Node, path, msg string) []*Error {
		return []*Error{{File: file, Line: n.Line, Column: n.Column, Path: path, Message: msg}}
	}
	if looksSecret(apiVersion.Value) {
		return nil, at(apiVersion, "apiVersion", secretMessage)
	}
	if apiVersion.Value != APIVersion {
		return nil, at(apiVersion, "apiVersion", fmt.Sprintf("unsupported version %s; this version of lemano reads %s", snippet(apiVersion.Value), APIVersion))
	}
	kindNode, ok := scalarField(root, "kind")
	if !ok {
		return nil, at(root, "kind", "required field is missing")
	}
	if looksSecret(kindNode.Value) {
		return nil, at(kindNode, "kind", secretMessage)
	}
	if kindNode.Value != Kind {
		return nil, at(kindNode, "kind", fmt.Sprintf("unknown kind %s in group %s; the only kind is %s", snippet(kindNode.Value), Group, Kind))
	}

	c := newConverter()
	inst := c.convert(root, sch, "", "", 0)
	issues := c.issues
	if c.secret {
		// Report only the secrets: other messages might repeat them.
		issues = slices.DeleteFunc(slices.Clone(issues), func(i issue) bool { return i.msg != secretMessage })
	} else {
		issues = append(issues, c.validate(sch, inst)...)
	}
	var t *Target
	if len(issues) == 0 {
		var more []issue
		t, more = c.build(file, dir, inst, root.Line)
		issues = append(issues, more...)
		if t != nil && !generated {
			names := importedLabels(t)
			slices.Sort(names)
			for _, name := range names {
				issues = append(issues, issue{
					pos: c.keyOrValue("/metadata/labels/" + escapePointer(name)),
					msg: "label names of the form SCHEME.lemano.NAME are reserved for the files that programs installed beside lemano generate",
				})
			}
		}
	}
	if len(issues) > 0 {
		return nil, toErrors(file, issues)
	}
	return t, nil
}

// scalarField returns the value of a top-level scalar field, read without
// the schema because it decides whether the document is Lemano's at all.
func scalarField(m *yaml.Node, name string) (*yaml.Node, bool) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if k, v := m.Content[i], m.Content[i+1]; k.Kind == yaml.ScalarNode && k.Value == name {
			return v, v.Kind == yaml.ScalarNode
		}
	}
	return nil, false
}

// toErrors places issues in file, in line order.
func toErrors(file string, issues []issue) []*Error {
	slices.SortStableFunc(issues, func(a, b issue) int {
		if a.pos.Line != b.pos.Line {
			return a.pos.Line - b.pos.Line
		}
		return a.pos.Column - b.pos.Column
	})
	errs := make([]*Error, len(issues))
	for i, is := range issues {
		errs[i] = &Error{File: file, Line: is.pos.Line, Column: is.pos.Column, Path: is.pos.Path, Message: is.msg}
	}
	return errs
}

// build makes a Target from a document that passed the schema, then checks
// what a schema cannot: that the credential reference parses, that the
// durations are positive and that the connector accepts the host and user.
func (c *converter) build(file, dir string, inst any, line int) (*Target, []issue) {
	root, _ := inst.(map[string]any)
	meta := mapField(root, "metadata")
	conn := mapField(mapField(root, "spec"), "connector")
	timeouts := mapField(conn, "timeouts")

	t := &Target{
		Name:   stringField(meta, "name"),
		Labels: map[string]string{},
		Connector: Connector{
			Type:       stringField(conn, "type"),
			Host:       stringField(conn, "host"),
			Port:       connector.DefaultPort,
			User:       connector.DefaultUser,
			Credential: stringField(conn, "credential"),
			Privilege:  PrivilegeRoot,
		},
		File: file,
		Line: line,
	}
	for k, v := range mapField(meta, "labels") {
		s, _ := v.(string)
		t.Labels[k] = s
	}
	if p, ok := conn["port"].(int64); ok {
		t.Connector.Port = int(p)
	} else {
		t.Connector.Defaulted = append(t.Connector.Defaulted, SettingPort)
	}
	if u := stringField(conn, "user"); u != "" {
		t.Connector.User = u
	} else {
		t.Connector.Defaulted = append(t.Connector.Defaulted, SettingUser)
	}
	if _, ok := conn["credential"]; !ok {
		t.Connector.Defaulted = append(t.Connector.Defaulted, SettingCredential)
	}
	t.Connector.SSHConfig = true
	if b, ok := conn["sshConfig"].(bool); ok {
		t.Connector.SSHConfig = b
	}
	if p := stringField(conn, "privilege"); p != "" {
		t.Connector.Privilege = p
	}

	var issues []issue
	const base = "/spec/connector"

	cred, err := connector.ParseCredential(t.Connector.Credential)
	if err != nil {
		issues = append(issues, issue{pos: c.keyOrValue(base + "/credential"), msg: err.Error()})
	} else if cred.Kind == connector.CredentialFile && !filepath.IsAbs(cred.Value) {
		// Relative to the file that declares it, not to the working
		// directory, so the same files work from anywhere.
		cred.Value = filepath.Join(dir, filepath.FromSlash(cred.Value))
	}
	t.Connector.Credential = cred.String()

	for _, f := range []struct {
		field string
		dst   *string
	}{{"password", &t.Connector.Password}, {"sudoPassword", &t.Connector.SudoPassword}} {
		ref, ok := conn[f.field].(string)
		if !ok {
			continue
		}
		parsed, err := connector.ParseSecretRef(ref)
		if err != nil {
			// The message never repeats the value: it may be a password.
			issues = append(issues, issue{pos: c.keyOrValue(base + "/" + f.field), msg: err.Error()})
			continue
		}
		if parsed.Kind == connector.SecretFile && !filepath.IsAbs(parsed.Value) {
			parsed.Value = filepath.Join(dir, filepath.FromSlash(parsed.Value))
		}
		*f.dst = parsed.String()
	}
	// A credential helper reads the relative paths of its references
	// against the target file's folder, as a file: path is.
	t.Connector.ReferenceDir = dir

	for _, d := range []struct {
		name string
		dst  *time.Duration
	}{
		{"connect", &t.Connector.Timeouts.Connect},
		{"command", &t.Connector.Timeouts.Command},
		{"pass", &t.Connector.Timeouts.Pass},
	} {
		s, ok := timeouts[d.name].(string)
		if !ok {
			continue
		}
		pos := c.pos[base+"/timeouts/"+d.name]
		v, err := time.ParseDuration(s)
		switch {
		case err != nil:
			issues = append(issues, issue{pos: pos, msg: "not a valid duration, for example 10s or 2m"})
		case v <= 0:
			issues = append(issues, issue{pos: pos, msg: "must be positive"})
		default:
			*d.dst = v
		}
	}
	t.Connector.Timeouts = t.Connector.Timeouts.WithDefaults()

	t.Connector.ProxyJump = stringField(conn, "proxyJump")
	t.Connector.ProxyCommand = stringField(conn, "proxyCommand")
	t.Connector.HostKey = stringOrList(conn, "hostKey")
	if _, err := connector.ParseHostKeys(t.Connector.HostKey); err != nil {
		issues = append(issues, issue{pos: c.keyOrValue(base + "/hostKey"), msg: err.Error()})
	}
	if t.Connector.ProxyJump != "" {
		if _, err := ParseProxyJump(t.Connector.ProxyJump); err != nil {
			issues = append(issues, issue{pos: c.keyOrValue(base + "/proxyJump"), msg: err.Error()})
		} else if _, err := connector.ParseProxyJump(t.Connector.ProxyJump); err != nil {
			// The connector reads the list again when it connects; a list
			// it would refuse is refused here, without repeating it.
			issues = append(issues, issue{pos: c.keyOrValue(base + "/proxyJump"), msg: "is not a jump host list the SSH connector accepts"})
		}
	}
	if cmd := t.Connector.ProxyCommand; cmd != "" {
		// The command may hold a secret: say what is wrong, not what it says.
		if strings.ContainsFunc(cmd, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			issues = append(issues, issue{pos: c.keyOrValue(base + "/proxyCommand"), msg: "must be one line without control characters"})
		}
		if j := t.Connector.ProxyJump; j != "" && j != ProxyJumpNone {
			issues = append(issues, issue{pos: c.keyOrValue(base + "/proxyCommand"), msg: "cannot be combined with proxyJump: use one or the other"})
		}
	}

	disc := mapField(mapField(root, "spec"), "discovery")
	t.Discovery.IncludePaths = stringList(disc, "includePaths")
	t.Discovery.ExcludePaths = stringList(disc, "excludePaths")
	t.Discovery.ContentExcludePaths = stringList(disc, "contentExcludePaths")
	if list, ok := disc["acceptNotRead"].([]any); ok {
		for i, v := range list {
			m, _ := v.(map[string]any)
			reason := stringField(m, "reason")
			if !slices.Contains(discovery.AcceptableReasons, reason) {
				// The schema refuses it too; this keeps a file that
				// skipped the schema from accepting a reason that can
				// never be accepted.
				issues = append(issues, issue{pos: c.keyOrValue("/spec/discovery/acceptNotRead/" + strconv.Itoa(i) + "/reason"),
					msg: "must be one of " + strings.Join(discovery.AcceptableReasons, ", ")})
				continue
			}
			t.Discovery.AcceptNotRead = append(t.Discovery.AcceptNotRead, AcceptNotRead{Reason: reason, Paths: stringList(m, "paths")})
		}
	}
	t.Discovery.Interval = DefaultInterval
	if s, ok := disc["interval"].(string); ok {
		pos := c.pos["/spec/discovery/interval"]
		v, err := time.ParseDuration(s)
		switch {
		case err != nil:
			issues = append(issues, issue{pos: pos, msg: "not a valid duration, for example 30m or 1h"})
		case v < MinInterval || v > MaxInterval:
			issues = append(issues, issue{pos: pos, msg: fmt.Sprintf("must be from %s to %s", MinInterval, MaxInterval)})
		default:
			t.Discovery.Interval = v
		}
	}
	t.Discovery.PackageCheckInterval = DefaultPackageCheckInterval
	if s, ok := disc["packageCheckInterval"].(string); ok {
		pos := c.pos["/spec/discovery/packageCheckInterval"]
		v, err := time.ParseDuration(s)
		switch {
		case err != nil:
			issues = append(issues, issue{pos: pos, msg: "not a valid duration, for example 12h or 168h"})
		case v < MinPackageCheckInterval || v > MaxPackageCheckInterval:
			issues = append(issues, issue{pos: pos, msg: fmt.Sprintf("must be from %s to %s", MinPackageCheckInterval, MaxPackageCheckInterval)})
		default:
			t.Discovery.PackageCheckInterval = v
		}
	}
	t.Discovery.ContentLimit = files.DefaultContentLimit
	if s, ok := disc["contentLimit"].(string); ok {
		n, err := files.ParseContentLimit(s)
		if err != nil {
			issues = append(issues, issue{pos: c.pos["/spec/discovery/contentLimit"], msg: err.Error()})
		} else {
			t.Discovery.ContentLimit = n
		}
	}
	t.Discovery.AddedFileLimit = files.DefaultAddedFileLimit
	if s, ok := disc["addedFileLimit"].(string); ok {
		n, err := files.ParseContentLimit(s)
		if err != nil {
			issues = append(issues, issue{pos: c.pos["/spec/discovery/addedFileLimit"], msg: err.Error()})
		} else {
			t.Discovery.AddedFileLimit = n
		}
	}
	if uf := mapField(disc, "userFiles"); uf != nil {
		t.Discovery.UserFiles.Users = stringList(uf, "users")
		for i, u := range t.Discovery.UserFiles.Users {
			if !validUserName(u) {
				issues = append(issues, issue{pos: c.keyOrValue("/spec/discovery/userFiles/users/" + strconv.Itoa(i)), msg: "must be a user name: letters, digits, '.', '_' or '-', not starting with '-'"})
			}
		}
		if len(t.Discovery.UserFiles.Users) == 0 {
			issues = append(issues, issue{pos: c.keyOrValue("/spec/discovery/userFiles"), msg: "must name the users, in users"})
		}
		if b, ok := uf["preset"].(bool); ok {
			t.Discovery.UserFiles.NoPreset = !b
		}
		t.Discovery.UserFiles.Paths = stringList(uf, "paths")
		for i, p := range t.Discovery.UserFiles.Paths {
			if !files.ValidUserPath(p) {
				issues = append(issues, issue{pos: c.keyOrValue("/spec/discovery/userFiles/paths/" + strconv.Itoa(i)), msg: "must be a path relative to the home, without '.' or '..'"})
			}
		}
	}
	t.Discovery.AddedFileCount = files.DefaultAddedFileCount
	if n, ok := disc["addedFileCount"].(int64); ok {
		if n < 1 || n > files.MaxAddedFileCount {
			issues = append(issues, issue{pos: c.pos["/spec/discovery/addedFileCount"], msg: fmt.Sprintf("must be from 1 to %d", files.MaxAddedFileCount)})
		} else {
			t.Discovery.AddedFileCount = int(n)
		}
	}

	// The connector checks host and user as a pair of a whole target. Check
	// each on its own with a known-good partner, to say which one is wrong.
	const goodHost = "example.com"
	for _, f := range []struct {
		field string
		check connector.Target
	}{
		{"host", connector.Target{Name: t.Name, Host: t.Connector.Host}},
		{"user", connector.Target{Name: t.Name, Host: goodHost, User: t.Connector.User}},
	} {
		if err := f.check.Validate(); err != nil {
			if inner := errors.Unwrap(err); inner != nil {
				err = inner
			}
			issues = append(issues, issue{pos: c.keyOrValue(base + "/" + f.field), msg: truncate(err.Error(), maxMessage)})
		}
	}
	if len(issues) > 0 {
		return nil, issues
	}
	return t, nil
}

func mapField(m map[string]any, name string) map[string]any {
	v, _ := m[name].(map[string]any)
	return v
}

func stringList(m map[string]any, name string) []string {
	list, _ := m[name].([]any)
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// stringOrList reads a setting that is one string or a list of them.
func stringOrList(m map[string]any, name string) []string {
	if s, ok := m[name].(string); ok {
		return []string{s}
	}
	return stringList(m, name)
}

func stringField(m map[string]any, name string) string {
	v, _ := m[name].(string)
	return v
}

// validUserName reports whether s is a user name the users' files may
// name: the portable characters of a login name.
func validUserName(s string) bool {
	if s == "" || len(s) > 256 || s[0] == '-' {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '_' && r != '-'
	})
}
