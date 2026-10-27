// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/store"
)

// secretName accepts a secret's name with or without its secret://
// prefix and checks it.
func secretName(name string) (string, error) {
	name = strings.TrimPrefix(name, "secret://")
	if err := connector.ValidateSecretName(name); err != nil {
		return "", invalidf("%s", err.Error())
	}
	return name, nil
}

// storeSecrets is the store as the provider of secret:// references.
type storeSecrets struct{ st *store.Store }

func (s storeSecrets) Secret(ctx context.Context, name string) (*connector.Secret, error) {
	v, err := s.st.Secret(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("secret://%s: %w in the store", name, connector.ErrSecretNotFound)
	}
	if err != nil {
		return nil, err
	}
	return connector.NewSecret(v), nil
}

// Secrets returns the store's secrets as the provider of secret://
// references.
func (e *Engine) Secrets() connector.SecretProvider { return storeSecrets{e.store} }

// SetSecret stores a secret, replacing one of the same name. The value is
// wiped once stored, whatever happens.
func (e *Engine) SetSecret(ctx context.Context, req v1alpha1.SetSecretRequest) (*v1alpha1.SetSecretResponse, error) {
	defer clear(req.Value)
	name, err := secretName(req.Name)
	if err != nil {
		return nil, err
	}
	if len(req.Value) == 0 {
		return nil, invalidf("the value of secret %s is empty", name)
	}
	replaced, err := e.store.PutSecret(ctx, name, req.Value)
	if err != nil {
		return nil, err
	}
	e.log.Info("secret stored", "name", name, "replaced", replaced)
	return &v1alpha1.SetSecretResponse{Name: name, Replaced: replaced, UpdatedAt: e.now().UTC().Truncate(time.Millisecond)}, nil
}

// ListSecrets lists the stored secrets, never their values.
func (e *Engine) ListSecrets(ctx context.Context) (*v1alpha1.SecretList, error) {
	infos, err := e.store.Secrets(ctx)
	if err != nil {
		return nil, err
	}
	out := &v1alpha1.SecretList{TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindSecretList},
		Items: []v1alpha1.SecretInfo{}}
	for _, i := range infos {
		out.Items = append(out.Items, v1alpha1.SecretInfo{Name: i.Name, CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt})
	}
	return out, nil
}

// DeleteSecret removes a stored secret.
func (e *Engine) DeleteSecret(ctx context.Context, req v1alpha1.DeleteSecretRequest) (*v1alpha1.DeleteSecretResponse, error) {
	name, err := secretName(req.Name)
	if err != nil {
		return nil, err
	}
	if err := e.store.DeleteSecret(ctx, name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("secret %s: %w", name, ErrNotFound)
		}
		return nil, err
	}
	e.log.Info("secret deleted", "name", name)
	return &v1alpha1.DeleteSecretResponse{Name: name}, nil
}
