// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package e2e holds the end-to-end tests of the lemano binary.
//
// The tests build the real binary, run it as a user would, and check what
// it does: its exit codes (the contract of the command-line reference), its
// "-o json" output, and the files it leaves behind. Human-readable output
// is matched loosely, because its wording may change. They cover the main
// workflows and the places where separate components meet; edge cases stay
// in the unit tests of the packages.
//
// The tests carry the build tag "e2e", so a plain "go test ./..." does not
// run them. Start the lab with "make lab-up", then run "make test-e2e", or
// "make test-e2e-docker" where the lab's network cannot be reached from the
// host. The lab is provisioned outside the tests: they read its target files
// from lab/.state/, or from the folder in the environment variable
// LEMANO_LAB_STATE (a relative path is taken from the repository root;
// lab/.state/vm for the virtual machine that lab/vm/seed.sh prepares). A
// test that needs a lab host skips when there is no lab state.
//
// Other environment variables:
//
//   - LEMANO_BINARY: a binary to test instead of building one; the programs
//     installed beside lemano (lemano-ansible) must be in its folder.
//   - LEMANO_E2E_REBOOT=1: also run the tests that reboot the virtual
//     machine or need its SELinux policy. Containers share the host
//     kernel's boot ID and cannot reboot, and do not enforce SELinux, so
//     only the virtual machine tier can run them.
//
// Every test runs the binary with its own home and XDG folders, so with its
// own store, key and known_hosts file. What the tests share is the lab's
// hosts, and the first discovery of each host: it runs once for the whole
// run, and a test that needs a host that has been read once starts from a
// copy of the store that discovery left (see baseline_e2e_test.go). A test
// whose subject is the first discovery itself, or that needs a store made
// another way, makes its own.
//
// The tests that change a host (its host name, its machine ID, a package, a
// user) restore it when they end. The hand-change scenarios, which change
// a host through several passes, are the slow ones: "go test -short" leaves
// them out, as "make test-e2e" does, and "make test-e2e-full" runs them.
//
// Every test is listed in selection/table.go with the code it exercises, so
// that "make test-e2e-changed" runs only the tests a change reaches.
//
// Every test is parallel. A test takes a lease on each lab host it uses
// before it touches the host (see lease_e2e_test.go): a shared lease if it
// only reads the host, an exclusive one if it changes the host or needs to
// see it unchanged for a while. Tests on different hosts overlap, tests that
// read a host together overlap, and a test that changes a host runs alone on
// it: no test reads a host while another changes it. A scenario that runs on
// every host takes one host at a time, so the hosts of a scenario run side
// by side. The helpers that reach a host fail a test that holds no lease on
// it. The tests never control Docker: a target that cannot be reached, or
// whose connection hangs, is a target file that points at an address chosen
// for that, see unreachable_e2e_test.go.
package e2e
