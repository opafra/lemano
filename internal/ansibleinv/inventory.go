// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// MaxInventorySize is the most JSON, in bytes, that is read: far more than
// an inventory of tens of thousands of hosts, and a bound on what a wrong
// file or a runaway command can make Lemano hold in memory.
const MaxInventorySize = 64 << 20

// Inventory is what ansible-inventory --list prints, reduced to what the
// import uses: the hosts with their variables, and the groups with their
// members.
type Inventory struct {
	// Hosts maps each host's inventory name to its variables, merged from
	// every group the host is in (ansible-inventory does the merging). A
	// host with no variable of its own has an empty map.
	//
	// The values can be secrets. Nothing outside this package reads the
	// map, and nothing in this package prints a value from it.
	Hosts map[string]map[string]any
	// Groups maps each group name to its direct hosts and child groups,
	// in the order the inventory lists them.
	Groups map[string]Group

	// Evaluated is set when Ansible evaluated the connection variables of
	// the hosts (see [Evaluate]): Values and Failed then say what they are.
	// An inventory read from a saved file has not been evaluated, and
	// templates and vault-encrypted values in it stay as they are.
	Evaluated bool
	// Values maps each host to the final value of each connection variable
	// Ansible evaluated for it, templates rendered and vault values
	// decrypted; a variable the host does not set is absent or nil. Like
	// Hosts, it can hold secrets and is never printed.
	Values map[string]map[string]any
	// Failed maps each host Ansible could not evaluate to its message (an
	// undefined variable, no vault password for a vaulted value).
	Failed map[string]string
}

// Group is a group of the inventory.
type Group struct {
	Hosts    []string
	Children []string
}

// ErrInventory is the error of a JSON document that is not what
// ansible-inventory --list prints. Its message never carries a value of the
// document.
var ErrInventory = errors.New("not the output of ansible-inventory --list")

// rawGroup is a group as the JSON writes it.
type rawGroup struct {
	Hosts    []string                   `json:"hosts"`
	Children []string                   `json:"children"`
	Vars     map[string]json.RawMessage `json:"vars"`
}

// Parse reads the JSON that ansible-inventory --list prints, at most
// [MaxInventorySize] bytes of it. It refuses the output of --export, which
// leaves group variables out of the hosts' variables, so that a host's
// port or user could be missing without a word.
//
// Errors say what is wrong with the document's shape and, for malformed
// JSON, at which byte; they never repeat any text of it, since it can hold
// passwords.
func Parse(r io.Reader) (*Inventory, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxInventorySize+1))
	if err != nil {
		return nil, fmt.Errorf("read the inventory: %w", err)
	}
	if len(data) > MaxInventorySize {
		return nil, fmt.Errorf("%w: larger than %d MiB", ErrInventory, MaxInventorySize>>20)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInventory, describeJSONError(err))
	}
	if len(top) == 0 {
		return nil, fmt.Errorf("%w: it is an empty object", ErrInventory)
	}

	inv := &Inventory{Hosts: map[string]map[string]any{}, Groups: map[string]Group{}}
	for name, raw := range top {
		if name == "_meta" {
			if err := readMeta(inv, raw); err != nil {
				return nil, err
			}
			continue
		}
		var g rawGroup
		if err := json.Unmarshal(raw, &g); err != nil {
			return nil, fmt.Errorf("%w: group %q is not an object with hosts and children", ErrInventory, name)
		}
		if len(g.Vars) > 0 {
			return nil, fmt.Errorf("%w: group %q has variables of its own, which is how --export writes it; "+
				"make the file with ansible-inventory --list, without --export", ErrInventory, name)
		}
		inv.Groups[name] = Group{Hosts: g.Hosts, Children: g.Children}
		for _, h := range g.Hosts {
			if _, ok := inv.Hosts[h]; !ok {
				inv.Hosts[h] = map[string]any{}
			}
		}
	}
	if _, ok := top["_meta"]; !ok {
		return nil, fmt.Errorf("%w: there is no _meta.hostvars, so the hosts' variables are missing", ErrInventory)
	}
	return inv, nil
}

func readMeta(inv *Inventory, raw json.RawMessage) error {
	var meta struct {
		Hostvars map[string]json.RawMessage `json:"hostvars"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return fmt.Errorf("%w: _meta is not an object with hostvars", ErrInventory)
	}
	for host, rawVars := range meta.Hostvars {
		// Numbers stay exact: a port is an integer, never a float.
		dec := json.NewDecoder(bytes.NewReader(rawVars))
		dec.UseNumber()
		vars := map[string]any{}
		if err := dec.Decode(&vars); err != nil {
			return fmt.Errorf("%w: the variables of host %q are not an object", ErrInventory, host)
		}
		inv.Hosts[host] = vars
	}
	return nil
}

// describeJSONError says where JSON is malformed without quoting it:
// encoding/json's own message names the offending character, which could
// be a piece of a password.
func describeJSONError(err error) string {
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		if strings.HasPrefix(syn.Error(), "unexpected end") {
			return "the JSON ends too soon"
		}
		return fmt.Sprintf("invalid JSON at byte %d", syn.Offset)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return "the JSON ends too soon"
	}
	var typ *json.UnmarshalTypeError
	if errors.As(err, &typ) {
		return "the top level is not an object"
	}
	return "invalid JSON"
}

// HostNames returns the inventory's host names in order.
func (inv *Inventory) HostNames() []string {
	names := make([]string, 0, len(inv.Hosts))
	for n := range inv.Hosts {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
