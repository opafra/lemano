// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"fmt"
	"time"

	yaml "go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/internal/targets"
)

// The shape of one target document, in the order its fields are written.
type (
	document struct {
		APIVersion string   `yaml:"apiVersion"`
		Kind       string   `yaml:"kind"`
		Metadata   metadata `yaml:"metadata"`
		Spec       spec     `yaml:"spec"`
	}
	metadata struct {
		Name   string            `yaml:"name"`
		Labels map[string]string `yaml:"labels,omitempty"`
	}
	spec struct {
		Connector connectorSpec  `yaml:"connector"`
		Discovery *discoverySpec `yaml:"discovery,omitempty"`
	}
	discoverySpec struct {
		UserFiles map[string]any `yaml:"userFiles"`
	}
	connectorSpec struct {
		Type         string        `yaml:"type"`
		Host         string        `yaml:"host"`
		Port         int           `yaml:"port,omitempty"`
		User         string        `yaml:"user,omitempty"`
		Privilege    string        `yaml:"privilege,omitempty"`
		Credential   string        `yaml:"credential,omitempty"`
		Password     string        `yaml:"password,omitempty"`
		SudoPassword string        `yaml:"sudoPassword,omitempty"`
		ProxyJump    string        `yaml:"proxyJump,omitempty"`
		ProxyCommand string        `yaml:"proxyCommand,omitempty"`
		Timeouts     *timeoutsSpec `yaml:"timeouts,omitempty"`
	}
	timeoutsSpec struct {
		Connect string `yaml:"connect"`
	}
)

// renderHost writes the YAML document of a host's target, with a comment
// line for each of its notes. The text ends with a newline and has no
// document separator.
func renderHost(h *Host) (string, error) {
	doc := document{
		APIVersion: targets.APIVersion,
		Kind:       targets.Kind,
		Metadata:   metadata{Name: h.Name},
		Spec: spec{Connector: connectorSpec{
			Type:         targets.ConnectorSSH,
			Host:         h.Address,
			Port:         h.Port,
			User:         h.User,
			Password:     h.Password,
			SudoPassword: h.SudoPassword,
			ProxyJump:    h.ProxyJump,
			ProxyCommand: h.ProxyCommand,
		}},
	}
	if h.ConnectTimeout != 0 {
		doc.Spec.Connector.Timeouts = &timeoutsSpec{Connect: connectDuration(h.ConnectTimeout)}
	}
	if h.PrivilegeUser {
		doc.Spec.Connector.Privilege = targets.PrivilegeUser
	}
	if uf := UserFilesSettings(h.UserFiles); uf != nil {
		doc.Spec.Discovery = &discoverySpec{UserFiles: uf}
	}
	if h.KeyFile != "" {
		doc.Spec.Connector.Credential = "file:" + h.KeyFile
	}
	if len(h.Groups) > 0 || h.HostLabel {
		doc.Metadata.Labels = make(map[string]string, len(h.Groups)+1)
		for _, g := range h.Groups {
			doc.Metadata.Labels[ImportedLabelPrefix+g] = "true"
		}
		if h.HostLabel {
			doc.Metadata.Labels[ImportedHostLabel] = h.Inventory
		}
	}

	var buf bytes.Buffer
	for _, n := range h.Notes {
		buf.WriteString("# " + oneLine(n) + "\n")
	}
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", fmt.Errorf("write the target of host %s: %w", h.Name, err)
	}
	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("write the target of host %s: %w", h.Name, err)
	}
	return buf.String(), nil
}

// connectDuration writes a number of seconds as a target file's duration.
func connectDuration(seconds int) string {
	return (time.Duration(seconds) * time.Second).String()
}
