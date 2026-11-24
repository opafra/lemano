// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// KindOrder is the one list of kinds that fixes the order in which a
// reader looks at a server: what is installed, what runs, accounts and
// access, how it is exposed, then the long section of files, scheduled
// work, mounts, and kernel settings last. The groups of a declaration,
// `state list` and `state pull --all` follow it. A kind that is not in the
// list comes after those that are, by name.
//
// It is a reading order and nothing else. Applying a declaration is not
// done in it: layer 2 computes its own order (what depends on what), as an
// export to Ansible does.
var KindOrder = []string{
	"Package", "Service", "User", "Group", "SshAuthorizedKey", "SudoRule",
	"FirewallRule", "File", "Cron", "Mount", "Swap", "Checkout", "Sysctl",
	"ContainerMount",
}

// compareKinds orders two kinds by KindOrder, kinds outside it after those
// in it, by name.
func compareKinds(a, b string) int {
	ra, rb := slices.Index(KindOrder, a), slices.Index(KindOrder, b)
	if ra < 0 {
		ra = len(KindOrder)
	}
	if rb < 0 {
		rb = len(KindOrder)
	}
	return cmp.Or(cmp.Compare(ra, rb), strings.Compare(a, b))
}

// inKindOrder puts the items of a list, which are sorted by kind name and
// identity, in KindOrder, keeping the order of the objects of a kind; and
// the kinds of a summary the same way.
func inKindOrder(items []v1alpha1.ObjectItem, summary *v1alpha1.StateSummary) {
	slices.SortStableFunc(items, func(a, b v1alpha1.ObjectItem) int { return compareKinds(a.Kind, b.Kind) })
	if summary != nil {
		slices.SortStableFunc(summary.Kinds, func(a, b v1alpha1.KindSummary) int { return compareKinds(a.Kind, b.Kind) })
	}
}
