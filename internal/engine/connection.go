// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
)

// Resolver fills a target's connection settings from the user's ssh
// configuration. The sshconfig package implements it.
type Resolver interface {
	// Resolve returns the target with the settings its file leaves out
	// filled, and how they were resolved. An error means the target must
	// not be connected.
	Resolve(ctx context.Context, t connector.Target) (connector.Target, connector.Resolution, error)
}

// resolve applies the resolver, if there is one. The connection is nil
// without a resolver.
func (e *Engine) resolve(ctx context.Context, t connector.Target) (connector.Target, *v1alpha1.Connection, error) {
	if e.resolver == nil {
		return t, nil, nil
	}
	rt, res, err := e.resolver.Resolve(ctx, t)
	if err != nil {
		return t, nil, fmt.Errorf("target %s: %w", t.Name, err)
	}
	return rt, apiConnection(rt, res), nil
}

// apiConnection describes a resolved target for the API.
func apiConnection(t connector.Target, res connector.Resolution) *v1alpha1.Connection {
	port := t.Port
	if port == 0 {
		port = connector.DefaultPort
	}
	c := &v1alpha1.Connection{
		SSHConfig:       string(res.SSHConfig),
		SSHConfigReason: res.Reason,
		Host:            t.Host,
		Port:            port,
		User:            t.Login(),
		IdentityFiles:   slices.Clone(t.IdentityFiles),
		IdentitiesOnly:  t.IdentitiesOnly,
		IdentityAgent:   t.IdentityAgent,
		ProxyCommand:    strings.TrimSpace(t.ProxyCommand) != "" && strings.TrimSpace(t.ProxyCommand) != connector.NoProxy,
		ConnectTimeout:  t.Timeouts.WithDefaults().Connect.String(),
		Notes:           slices.Clone(res.Notes),
	}
	if hops, err := t.Route(); err == nil {
		for _, h := range hops {
			c.Jumps = append(c.Jumps, h.Login()+"@"+h.Address())
			if strings.TrimSpace(h.ProxyCommand) != "" {
				c.ProxyCommand = true
			}
		}
	}
	if len(res.Sources) > 0 {
		c.Sources = map[string]string{}
		for k, v := range maps.All(res.Sources) {
			c.Sources[k] = string(v)
		}
	}
	return c
}

// jumpTarget returns, as a target of its own, the jump host of t that
// jump names (host:port, or host for port 22, or the hop as the jump list
// writes it), reached through the hops before it.
func jumpTarget(t connector.Target, jump string) (connector.Target, error) {
	hops, err := t.Route()
	if err != nil {
		return connector.Target{}, err
	}
	want := strings.ToLower(jump)
	if _, _, err := net.SplitHostPort(want); err != nil {
		want = net.JoinHostPort(want, strconv.Itoa(connector.DefaultPort))
	}
	var names []string
	for i, h := range hops {
		names = append(names, h.Address())
		if h.Address() != want && h.Name != jump {
			continue
		}
		jt := connector.Target{
			// A jump host's default login is the local user name, not
			// the target's default.
			Name: t.Name, Host: h.Host, Port: h.Port, User: h.Login(),
			IdentityFiles: h.IdentityFiles, DefaultIdentityFiles: h.DefaultIdentityFiles,
			IdentityAgent: h.IdentityAgent, IdentitiesOnly: h.IdentitiesOnly,
			Jumps: slices.Clone(hops[:i]), Timeouts: t.Timeouts,
		}
		if i == 0 {
			jt.ProxyCommand = h.ProxyCommand
		}
		return jt, nil
	}
	if len(names) == 0 {
		return connector.Target{}, invalidf("target %s has no jump host", t.Name)
	}
	return connector.Target{}, invalidf("target %s has no jump host %s; its jump hosts are %s", t.Name, jump, strings.Join(names, ", "))
}
