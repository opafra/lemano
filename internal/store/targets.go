// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Target is the store's copy of a target: the definition last loaded from
// its file, which stays the source, and the identity the engine has seen.
type Target struct {
	// Name is the target's name, unique in the store.
	Name string
	// Spec is the target as loaded, in JSON: connector settings with
	// credential references, never credentials, and labels.
	Spec json.RawMessage
	// MachineAppID and HostKeySHA256 are the target's identity, empty
	// until a pass has seen it.
	MachineAppID  string
	HostKeySHA256 string
	// UID names the target's current life (the targetUid of its
	// generations); empty until the engine sets it.
	UID string
	// Conditions is a JSON array of the target's conditions, such as an
	// identity change awaiting confirmation. The engine defines them.
	Conditions json.RawMessage
	// CreatedAt and UpdatedAt are set by the store, to the millisecond.
	CreatedAt time.Time
	UpdatedAt time.Time
}

// PutTarget inserts a target or replaces the stored copy of one, keeping
// its creation time.
func (s *Store) PutTarget(ctx context.Context, t Target) error {
	if t.Name == "" {
		return fmt.Errorf("put target: %w: name is empty", ErrInvalid)
	}
	if !json.Valid(t.Spec) {
		return fmt.Errorf("put target %s: %w: spec is not JSON", t.Name, ErrInvalid)
	}
	conditions := t.Conditions
	if len(conditions) == 0 {
		conditions = json.RawMessage("[]")
	}
	if !json.Valid(conditions) {
		return fmt.Errorf("put target %s: %w: conditions are not JSON", t.Name, ErrInvalid)
	}
	now := nowMillis()
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO targets
		(name, spec, machine_app_id, host_key_sha256, target_uid, conditions, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET
			spec = excluded.spec,
			machine_app_id = excluded.machine_app_id,
			host_key_sha256 = excluded.host_key_sha256,
			target_uid = excluded.target_uid,
			conditions = excluded.conditions,
			updated_at = excluded.updated_at`,
		t.Name, string(t.Spec), nullString(t.MachineAppID), nullString(t.HostKeySHA256), nullString(t.UID),
		string(conditions), now, now); err != nil {
		return fmt.Errorf("put target %s: %w", t.Name, err)
	}
	return nil
}

const targetColumns = "name, spec, machine_app_id, host_key_sha256, target_uid, conditions, created_at, updated_at"

// Target returns the stored copy of the target name, or an error wrapping
// ErrNotFound.
func (s *Store) Target(ctx context.Context, name string) (Target, error) {
	row := s.reader.QueryRowContext(ctx, "SELECT "+targetColumns+" FROM targets WHERE name = ?", name)
	t, err := scanTarget(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Target{}, fmt.Errorf("target %s: %w", name, ErrNotFound)
	}
	if err != nil {
		return Target{}, fmt.Errorf("target %s: %w", name, err)
	}
	return t, nil
}

// Targets returns every stored target, by name.
func (s *Store) Targets(ctx context.Context) ([]Target, error) {
	rows, err := s.reader.QueryContext(ctx, "SELECT "+targetColumns+" FROM targets ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Target{}
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, fmt.Errorf("targets: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("targets: %w", err)
	}
	return out, nil
}

func scanTarget(sc scanner) (Target, error) {
	var (
		t                 Target
		spec, conditions  string
		machine, hostKey  sql.NullString
		uid               sql.NullString
		created, modified int64
	)
	if err := sc.Scan(&t.Name, &spec, &machine, &hostKey, &uid, &conditions, &created, &modified); err != nil {
		return Target{}, err
	}
	t.Spec = json.RawMessage(spec)
	t.MachineAppID = machine.String
	t.HostKeySHA256 = hostKey.String
	t.UID = uid.String
	t.Conditions = json.RawMessage(conditions)
	t.CreatedAt = time.UnixMilli(created).UTC()
	t.UpdatedAt = time.UnixMilli(modified).UTC()
	return t, nil
}
