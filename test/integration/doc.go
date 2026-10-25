// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package integration holds the tests that run Lemano's packages against
// the hosts of the test lab (directory lab/).
//
// The tests carry the build tag "integration", so a plain "go test ./..."
// does not run them. Start the lab with "make lab-up", then run
// "make test-integration". The lab's target files are read from
// lab/.state/, or from the folder in the environment variable
// LEMANO_LAB_STATE (a relative path is taken from the repository root;
// lab/.state/vm for the VM that lab/vm/seed.sh prepares); the tests skip
// when there is none.
//
// The hosts sit on a Docker network with no route to the outside, so the
// tests run where that network is reachable: on a Linux host, or in a
// container joined to the lab's network.
//
// The tests drive the engine packages directly: the SSH connector, the
// identity script and the discovery document. The tests of the lemano
// binary itself are in test/e2e.
package integration
