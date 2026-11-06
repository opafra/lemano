// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A restart reports a change on every run: alone it is no drift.
func TestCompareRestartIsNoDrift(t *testing.T) {
	objs := &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{
		obj("Service", "nginx.service", map[string]any{"unitFileState": "enabled", "activeState": "active"}),
	}}
	tests := []struct {
		name string
		args map[string]string
		want string
	}{
		{"restarted", map[string]string{"name": "nginx", "state": "restarted"}, StateInSync},
		{"reloaded", map[string]string{"name": "nginx", "state": "reloaded"}, StateInSync},
		{"restarted and enabled", map[string]string{"name": "nginx", "state": "restarted", "enabled": "true"}, StateDrifted},
		{"started", map[string]string{"name": "nginx", "state": "started"}, StateDrifted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tasks := []TaskResult{{Name: "nginx", Action: "ansible.builtin.systemd", Changed: true, Args: tt.args}}
			hc := Compare("web1", objs, tasks, nil, "")
			got := ""
			for _, o := range hc.Objects {
				if strings.HasPrefix(o.ID, "Service/nginx") {
					got = o.State
				}
			}
			if got != tt.want {
				t.Errorf("state = %q, want %q (%+v)", got, tt.want, hc.Objects)
			}
		})
	}
}
