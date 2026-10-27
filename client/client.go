// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"

	"github.com/opafra/lemano/api/v1alpha1"
)

// Environment variables the client reads.
const (
	// EnvStore names the store's path, unless the caller gives one.
	EnvStore = "LEMANO_STORE"
	// EnvPassphrase holds a passphrase that seals the store instead of
	// the key file.
	EnvPassphrase = "LEMANO_PASSPHRASE" //nolint:gosec // G101: the name of an environment variable, not a credential
	// EnvSSHConfig names the ssh configuration file that connection
	// settings are resolved from, or "none" to read none, unless the
	// caller gives one.
	EnvSSHConfig = "LEMANO_SSH_CONFIG"
)

// Interface is what a client of the engine can do. Every method returns
// errors as *v1alpha1.Error.
type Interface interface {
	// Init creates the store and, unless a passphrase is used, its key
	// file.
	Init(ctx context.Context, req v1alpha1.InitRequest) (*v1alpha1.InitResponse, error)
	// Version describes the engine.
	Version(ctx context.Context) (*v1alpha1.VersionInfo, error)
	// Discover runs a discovery pass on targets.
	Discover(ctx context.Context, req v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error)
	// GetTargets lists the targets the store knows.
	GetTargets(ctx context.Context, req v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error)
	// GetTarget returns one target with its status.
	GetTarget(ctx context.Context, req v1alpha1.GetTargetRequest) (*v1alpha1.Target, error)
	// History returns a target's generations, and passes if asked.
	History(ctx context.Context, req v1alpha1.HistoryRequest) (*v1alpha1.History, error)
	// Diff compares two generations of a target, or its baseline with a
	// generation.
	Diff(ctx context.Context, req v1alpha1.DiffRequest) (*v1alpha1.Diff, error)
	// GetObjects returns the objects of a generation of a target, with the
	// conditions and notes their kinds declare.
	GetObjects(ctx context.Context, req v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error)
	// Baseline sets or shows a target's baseline.
	Baseline(ctx context.Context, req v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error)
	// Verify checks a target's hash chain.
	Verify(ctx context.Context, req v1alpha1.VerifyRequest) (*v1alpha1.VerifyResult, error)
	// Unlock releases a target's lock whoever holds it.
	Unlock(ctx context.Context, req v1alpha1.UnlockRequest) (*v1alpha1.UnlockResponse, error)
	// RekeyTarget re-pins a target's host key to the given fingerprint.
	RekeyTarget(ctx context.Context, req v1alpha1.RekeyRequest) (*v1alpha1.RekeyResponse, error)
	// SetSecret stores a secret, replacing one of the same name; the
	// request's value is wiped.
	SetSecret(ctx context.Context, req v1alpha1.SetSecretRequest) (*v1alpha1.SetSecretResponse, error)
	// ListSecrets lists the stored secrets, never their values.
	ListSecrets(ctx context.Context) (*v1alpha1.SecretList, error)
	// DeleteSecret removes a stored secret.
	DeleteSecret(ctx context.Context, req v1alpha1.DeleteSecretRequest) (*v1alpha1.DeleteSecretResponse, error)
	// ConfirmIdentity accepts a target's new machine identity.
	ConfirmIdentity(ctx context.Context, req v1alpha1.ConfirmIdentityRequest) (*v1alpha1.ConfirmIdentityResponse, error)
	// ImportAnsible writes the hosts of an Ansible inventory as targets in
	// one generated file. It needs no store.
	ImportAnsible(ctx context.Context, req v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error)
	// Close releases what the client holds, such as an open store.
	Close() error
}
