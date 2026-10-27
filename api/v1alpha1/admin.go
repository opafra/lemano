// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import "time"

// InitRequest creates a store and, unless a passphrase is used, its key
// file. Paths are resolved by the client.
type InitRequest struct{}

// InitResponse says what init created.
type InitResponse struct {
	// StorePath is the new store.
	StorePath string `json:"storePath"`
	// KeyPath is the key file that seals the store; empty when the store
	// is sealed by a passphrase.
	KeyPath string `json:"keyPath,omitempty"`
	// KeyCreated is false when an existing key file was used.
	KeyCreated bool `json:"keyCreated"`
}

// VersionInfo describes the engine and the formats it reads and writes.
type VersionInfo struct {
	// Engine is the engine's release version.
	Engine string `json:"engine"`
	// Wire is the version of the record stream discovery scripts emit.
	Wire int `json:"wire"`
	// Script is the version of the identity script.
	Script string `json:"script"`
	// StoreSchema is the newest store schema version this engine writes.
	StoreSchema int `json:"storeSchema"`
	// GenerationFormat is the version of the generation record format.
	GenerationFormat int `json:"generationFormat"`
	// Go is the Go version the engine was built with.
	Go string `json:"go"`
}

// UnlockRequest releases a target's lock whoever holds it. It does not
// touch the target or its history.
type UnlockRequest struct {
	Name string `json:"name"`
}

// UnlockResponse names the holder whose lock was released.
type UnlockResponse struct {
	Target string     `json:"target"`
	Holder LockHolder `json:"holder"`
}

// LockHolder describes who holds a target's lock.
type LockHolder struct {
	// ID identifies the lock.
	ID       string `json:"id"`
	User     string `json:"user"`
	Hostname string `json:"hostname"`
	PID      int    `json:"pid"`
	// Command is the command that took the lock, for example discover.
	Command       string    `json:"command"`
	EngineVersion string    `json:"engineVersion"`
	AcquiredAt    time.Time `json:"acquiredAt"`
}

// RekeyRequest replaces the host key pinned for a target with the key it
// presents now, only if that key has exactly the given fingerprint.
type RekeyRequest struct {
	Name string `json:"name"`
	// Fingerprint is "SHA256:..." as ssh-keygen -l prints it, obtained
	// from a trusted channel.
	Fingerprint string `json:"fingerprint"`
	// Filename, if set, is where the target's file is read from; otherwise
	// the copy the store keeps from the last discover is used.
	Filename string `json:"filename,omitempty"`
	// Jump, if set, names one of the target's jump hosts, as host:port or
	// host: that hop's key is re-pinned instead of the target's.
	Jump string `json:"jump,omitempty"`
}

// RekeyResponse names the key now pinned.
type RekeyResponse struct {
	Target string `json:"target"`
	// Jump is the jump host whose key was pinned, as host:port; empty
	// for the target's own key.
	Jump    string  `json:"jump,omitempty"`
	HostKey HostKey `json:"hostKey"`
}

// ConfirmIdentityRequest accepts a target's new machine identity after an
// IdentityChanged condition.
type ConfirmIdentityRequest struct {
	Name string `json:"name"`
}

// ConfirmIdentityResponse names the identity now accepted.
type ConfirmIdentityResponse struct {
	Target string `json:"target"`
	// Previous and Current are the machine identities before and after.
	Previous string `json:"previous"`
	Current  string `json:"current"`
	// PreviousTargetUID is the life that ends; TargetUID the one that
	// starts, carried by the generations written from now on.
	PreviousTargetUID string `json:"previousTargetUid"`
	TargetUID         string `json:"targetUid"`
}
