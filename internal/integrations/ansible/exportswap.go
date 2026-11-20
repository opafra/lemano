// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"github.com/opafra/lemano/api/v1alpha1"
)

// swapHeader is the page mkswap keeps for its header: the kernel counts
// a swap file's size without it.
const swapHeader = 4096

// swapItem adds a swap file of /etc/fstab to the swaps of r, or returns
// why the swap is not exported.
func swapItem(it *v1alpha1.ObjectItem, r *roleHost) string {
	fs, _ := it.Status["fstab"].(map[string]any)
	switch statusString(it, "origin") {
	case "kernel":
		return NotExportedSwapByHand
	case "unit", "generator":
		return NotExportedSwapUnit
	}
	dev, _ := fs["device"].(string)
	if fs == nil || statusString(it, "type") != "file" || localDiskSource(dev) {
		return NotExportedSwapDisk
	}
	size := nested(it, "file", "sizeBytes")
	if size <= 0 {
		if live := nested(it, "live", "sizeBytes"); live > 0 {
			size = live + swapHeader
		}
	}
	if size <= 0 {
		return NotExportedSwapSize
	}
	const mib = 1 << 20
	s := map[string]any{"path": dev, "size_mib": int((size + mib - 1) / mib)}
	if o, _ := fs["options"].(string); o != "" {
		s["opts"] = o
	}
	if b, _ := statusBool(it, "active"); b {
		s["active"] = true
	}
	r.lists["swaps"] = append(r.lists["swaps"], s)
	return ""
}

// swapMade is the variable that holds which swap files the play made.
const swapMade = "swap_files_made"

// swapTasks makes each missing swap file, filled with zeros since the
// kernel refuses a file with holes, formats and turns on only the files
// it made, and writes their fstab lines.
func swapTasks(ref string) []any {
	made := "{{ " + swapMade + ".results }}"
	label := omap{{"label", "{{ item.item.path }}"}}
	return []any{
		omap{{"name", "Make the swap files"},
			{"ansible.builtin.command", omap{
				{"argv", []any{"dd", "if=/dev/zero", "of={{ item.path }}", "bs=1M", "count={{ item.size_mib }}"}},
				{"creates", "{{ item.path }}"}}},
			{"loop", ref}, {"loop_control", omap{{"label", "{{ item.path }}"}}}, {"register", swapMade}},
		// The file does not exist yet in check mode.
		omap{{"name", "Close the swap files to other users"},
			{"ansible.builtin.file", omap{{"path", "{{ item.path }}"}, {"owner", "root"}, {"group", "root"}, {"mode", "0600"}}},
			{"loop", ref}, {"loop_control", omap{{"label", "{{ item.path }}"}}}, {"when", "not ansible_check_mode"}},
		omap{{"name", "Format the swap files made"},
			{"ansible.builtin.command", omap{{"argv", []any{"mkswap", "{{ item.item.path }}"}}}},
			{"loop", made}, {"loop_control", label}, {"changed_when", true},
			{"when", []any{"item is changed", "not ansible_check_mode"}}},
		omap{{"name", "Turn on the swap files made"},
			{"ansible.builtin.command", omap{{"argv", []any{"swapon", "{{ item.item.path }}"}}}},
			{"loop", made}, {"loop_control", label}, {"changed_when", true},
			{"when", []any{"item is changed", "not ansible_check_mode", "item.item.active | default(false)"}}},
		omap{{"name", "Add the swap files to /etc/fstab"},
			{"ansible.posix.mount", omap{{"path", "none"}, {"src", "{{ item.path }}"}, {"fstype", "swap"},
				{"opts", "{{ item.opts | default('sw') }}"}, {"state", "present"}}},
			{"loop", ref}, {"loop_control", omap{{"label", "{{ item.path }}"}}}},
	}
}

// nested returns the number at status.outer.inner, or 0.
func nested(it *v1alpha1.ObjectItem, outer, inner string) float64 {
	m, _ := it.Status[outer].(map[string]any)
	switch v := m[inner].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}
