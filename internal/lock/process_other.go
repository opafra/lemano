// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build !unix

package lock

import "github.com/opafra/lemano/internal/store"

// selfIdentity is unknown: there is no way to read it.
func selfIdentity() identity { return identity{} }

// holderState cannot tell whether a process exists on this system, so it
// never says one is gone: a lock is never taken over, and only a forced
// unlock frees it. A lock that cannot be judged is not stolen.
func holderState(store.Lock, identity) verdict {
	return holderAlive
}
