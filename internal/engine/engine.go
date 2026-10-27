// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"sync"
	"time"
	"uuid"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/cond"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/wire"
)

// Rekeyer re-pins a target's host key. The SSH connector implements it.
type Rekeyer interface {
	// Rekey pins the key the target presents if its SHA-256 fingerprint
	// is exactly fingerprint.
	Rekey(ctx context.Context, t connector.Target, fingerprint string) (connector.HostKey, error)
}

// Config holds what an Engine works with. Store, Locker and Connect are
// required.
type Config struct {
	// Store is the open store.
	Store *store.Store
	// Locker hands out the per-target locks.
	Locker Locker
	// Connect returns the connector for one discovery run. With
	// acceptNewHostKey it pins the key of a target that has none pinned.
	Connect func(acceptNewHostKey bool) (connector.Connector, error)
	// Rekeyer re-pins host keys; nil makes RekeyTarget fail.
	Rekeyer Rekeyer
	// Resolver fills targets' connection settings from the user's ssh
	// configuration; nil connects with the target files' settings only.
	Resolver Resolver
	// Logger receives the engine's logs; nil discards them.
	Logger *slog.Logger
	// Version is the engine's release version, recorded in generations.
	Version string
	// Actor names who runs the engine (an OS user name), recorded in the
	// trigger of each generation.
	Actor string
	// Via is the channel requests come through: "cli" or "api".
	Via string
	// Kinds are the kinds a pass reads; nil means the built-in kinds.
	Kinds *kinds.Set
	// WriteStep runs the write step of a revert; nil makes a revert
	// fail before it connects, except a dry run.
	WriteStep WriteStep
}

// Engine runs discovery passes and answers questions about the recorded
// history. Its methods are safe for concurrent use.
type Engine struct {
	store    *store.Store
	locker   Locker
	connect  func(bool) (connector.Connector, error)
	rekeyer  Rekeyer
	resolver Resolver
	log      *slog.Logger
	version  string
	actor    string
	via      string
	kinds    *kinds.Set
	now      func() time.Time
	// loc is the time zone a summary's headline speaks in.
	loc *time.Location
	// sleep waits, or returns early with ctx's error.
	sleep func(ctx context.Context, d time.Duration) error

	writeStep WriteStep

	// condEnv builds the condition environment at its first use.
	condOnce     sync.Once
	condEnvValue *cond.Env
	condEnvErr   error
}

// New returns an Engine.
func New(cfg Config) (*Engine, error) {
	switch {
	case cfg.Store == nil:
		return nil, errors.New("engine: no store")
	case cfg.Locker == nil:
		return nil, errors.New("engine: no locker")
	case cfg.Connect == nil:
		return nil, errors.New("engine: no connector")
	}
	e := &Engine{
		store:    cfg.Store,
		locker:   cfg.Locker,
		connect:  cfg.Connect,
		rekeyer:  cfg.Rekeyer,
		resolver: cfg.Resolver,
		log:      cfg.Logger,
		version:  cfg.Version,
		actor:    cfg.Actor,
		via:      cfg.Via,
		kinds:    cfg.Kinds,
		now:      time.Now,
		loc:      time.Local,
		sleep:    sleepCtx,

		writeStep: cfg.WriteStep,
	}
	if e.kinds == nil {
		// Every declaration is checked here, at start, so a broken kind
		// stops the engine before any pass.
		set, err := kinds.Builtin()
		if err != nil {
			return nil, fmt.Errorf("engine: %w", err)
		}
		e.kinds = set
	}
	if e.log == nil {
		e.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if e.version == "" {
		e.version = "dev"
	}
	if e.via == "" {
		e.via = "cli"
	}
	return e, nil
}

// Version describes the engine and the formats it reads and writes.
func Version(engineVersion string) v1alpha1.VersionInfo {
	if engineVersion == "" {
		engineVersion = "dev"
	}
	return v1alpha1.VersionInfo{
		Engine:           engineVersion,
		Wire:             wire.Version,
		Script:           discovery.ScriptVersion,
		StoreSchema:      store.SchemaVersion(),
		GenerationFormat: store.Format,
		Go:               runtime.Version(),
	}
}

// newUID returns a new targetUid: a version 7 UUID, so that each life of
// a target has its own identifier.
func newUID() string {
	return uuid.NewV7().String()
}

// newID returns a time-ordered ID with the given prefix: "pass-<uuid>" or
// "run-<uuid>", with a version 7 UUID (RFC 9562).
func newID(prefix string) string {
	return prefix + "-" + uuid.NewV7().String()
}
