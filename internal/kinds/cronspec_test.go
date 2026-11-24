// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import "testing"

// A schedule field defaults to *, so a declaration never writes it; and a
// script of a periodic folder declares its period alone, since the system
// sets its time.
func TestCronSpecSchedulesAndPeriod(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("Cron")
	for _, f := range []string{"minute", "hour", "day", "month", "weekday"} {
		sf, ok := k.SpecField(f)
		if !ok || !sf.HasDefault || sf.Default != "*" {
			t.Errorf("%s = %+v, want the default *", f, sf)
		}
	}
	for name, spec := range map[string]map[string]any{
		"a period alone":            {"period": "daily", "user": "root", "command": "/etc/cron.daily/job"},
		"a schedule":                {"minute": "0", "hour": "3", "command": "x"},
		"the special form":          {"special": "@daily", "command": "x"},
		"every period":              {"period": "yearly"},
		"a location with a command": {"location": "cron.d", "command": "x"},
	} {
		if err := k.ValidateSpec(spec); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, spec := range map[string]map[string]any{
		"a period and a minute":   {"period": "daily", "minute": "0"},
		"a period and a hour":     {"period": "daily", "hour": "3"},
		"a period and a day":      {"period": "daily", "day": "1"},
		"a period and a month":    {"period": "daily", "month": "1"},
		"a period and a weekday":  {"period": "daily", "weekday": "1"},
		"a period and a special":  {"period": "daily", "special": "@daily"},
		"a period and a location": {"period": "daily", "location": "cron.d"},
		"an unknown period":       {"period": "fortnightly"},
	} {
		if err := k.ValidateSpec(spec); err == nil {
			t.Errorf("%s: the schema accepts it", name)
		}
	}
}
