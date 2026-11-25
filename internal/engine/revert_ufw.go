// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// ufwUnit is the unit a ufw reload is planned under. Its unit file has no
// reload action: the write step runs ufw reload for it.
const ufwUnit = "ufw"

// ufwNotEnabledNote is said of a ufw file written while ufw is off.
const ufwNotEnabledNote = "ufw is not enabled: these rules apply when it is enabled"

var ufwRulesFile = regexp.MustCompile(`^(before|after|user)6?\.rules$`)

// ufwFile reports whether p is a file that ufw reads when it loads its
// rules: the rule files, its configuration and kernel settings, its hooks
// and the defaults of its init script.
func ufwFile(p string) bool {
	switch p {
	case "/etc/default/ufw", "/etc/ufw/ufw.conf", "/etc/ufw/sysctl.conf", "/etc/ufw/before.init", "/etc/ufw/after.init":
		return true
	}
	dir, base := path.Split(p)
	return dir == "/etc/ufw/" && ufwRulesFile.MatchString(base)
}

// ufwEnabled reports whether the fresh pass read ufw as enabled in its
// configuration.
func (pl *planner) ufwEnabled(ctx context.Context) (bool, error) {
	for key := range pl.in.live {
		if !strings.HasPrefix(key, "FirewallRule/") {
			continue
		}
		st, err := pl.status(ctx, pl.in.live, key)
		if err != nil {
			return false, err
		}
		if st["backend"] == "ufw" && st["enabled"] == true {
			return true, nil
		}
	}
	return false, nil
}

// ufwReload adds the reload of ufw when the plan writes or deletes one of
// its files: the files only take effect when ufw loads them. While ufw is
// off nothing is loaded, and the files say so.
func (pl *planner) ufwReload(ctx context.Context) error {
	var touched []int
	for _, st := range pl.plan.steps {
		if (st.op == stepWrite || st.op == stepDelete) && ufwFile(st.name) {
			touched = append(touched, st.index)
		}
	}
	if len(touched) == 0 {
		return nil
	}
	enabled, err := pl.ufwEnabled(ctx)
	if err != nil {
		return err
	}
	if !enabled {
		for _, i := range touched {
			pl.plan.api.Changes[i].Note = ufwNotEnabledNote
		}
		return nil
	}
	id := objectKey(serviceKind, ufwUnit)
	if slices.ContainsFunc(pl.plan.api.Changes, func(c v1alpha1.RevertChange) bool { return c.ID == id }) {
		return nil
	}
	c := v1alpha1.RevertChange{ID: id, Op: v1alpha1.OpReload}
	if pl.in.userOnly {
		c.Skip = v1alpha1.SkipNeedsRoot
		pl.add(c, nil)
		return nil
	}
	pl.add(c, &revertStep{op: stepReload, name: ufwUnit + ".service"})
	return nil
}
