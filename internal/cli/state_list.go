// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

// objectFlags are the options of state list.
type objectFlags struct {
	kind       string
	generation int64
	flagged    bool
}

// stateListOne lists the objects of one generation of a target with their
// conditions and notes.
func (a *app) stateListOne(cmd *cobra.Command, name, output string, f objectFlags) error {
	req := v1alpha1.ObjectsRequest{Name: name, Kind: f.kind, Flagged: f.flagged, IncludeStatus: output != outputTable}
	if cmd.Flags().Changed("generation") {
		if f.generation < 0 {
			return usagef("%d is not a generation number (0, 1, 2, ...)", f.generation)
		}
		g := f.generation
		req.Generation = &g
	}
	c, err := a.getClient()
	if err != nil {
		return err
	}
	list, err := c.GetObjects(cmd.Context(), req)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if output != outputTable {
		return printObject(out, output, list)
	}
	if len(list.Items) == 0 {
		what := "no objects"
		if f.flagged {
			what = "no object has a condition or a note"
		}
		_, err := fmt.Fprintf(out, "%s in generation %d of %s\n", what, list.Generation, list.Target)
		return err
	}
	t := newTable(out, "KIND", "IDENTITY", "CONDITIONS", "NOTES")
	for _, it := range list.Items {
		t.row(it.Kind, it.ID, conditionNames(it.Conditions), orDash(strings.Join(it.Notes, "; ")))
	}
	if err := t.flush(); err != nil {
		return err
	}
	// What could not be judged is said, never left out.
	for _, it := range list.Items {
		for _, c := range it.Conditions {
			if c.Status != v1alpha1.ConditionTrue {
				_, _ = fmt.Fprintf(out, "cannot judge %s on %s/%s: %s: %s\n", c.Type, it.Kind, it.ID, c.Reason, c.Message)
			}
		}
		for _, p := range it.Problems {
			_, _ = fmt.Fprintf(out, "cannot compute a note of %s/%s: %s\n", it.Kind, it.ID, p)
		}
	}
	return nil
}

// stateListAll lists the objects of the latest generation of every
// target the selector keeps, in the order of the targets.
func (a *app) stateListAll(cmd *cobra.Command, selector, output string, f objectFlags) error {
	c, err := a.getClient()
	if err != nil {
		return err
	}
	targets, err := c.GetTargets(cmd.Context(), v1alpha1.GetTargetsRequest{Selector: selector})
	if err != nil {
		return err
	}
	all := v1alpha1.AllObjectList{Items: []v1alpha1.ObjectItem{}}
	for _, t := range targets.Items {
		if t.Status == nil || t.Status.LatestGeneration == nil {
			continue
		}
		list, err := c.GetObjects(cmd.Context(), v1alpha1.ObjectsRequest{
			Name: t.Metadata.Name, Kind: f.kind, Flagged: f.flagged, IncludeStatus: output != outputTable})
		if err != nil {
			return err
		}
		for _, it := range list.Items {
			gen := list.Generation
			it.Target, it.Generation = list.Target, &gen
			all.Items = append(all.Items, it)
		}
	}
	out := cmd.OutOrStdout()
	if output != outputTable {
		return printObject(out, output, all)
	}
	if len(all.Items) == 0 {
		what := "no objects"
		if f.flagged {
			what = "no object has a condition or a note"
		}
		_, err := fmt.Fprintf(out, "%s in the latest generation of any target\n", what)
		return err
	}
	t := newTable(out, "TARGET", "KIND", "IDENTITY", "CONDITIONS", "NOTES")
	for _, it := range all.Items {
		t.row(it.Target, it.Kind, it.ID, conditionNames(it.Conditions), orDash(strings.Join(it.Notes, "; ")))
	}
	if err := t.flush(); err != nil {
		return err
	}
	for _, it := range all.Items {
		for _, c := range it.Conditions {
			if c.Status != v1alpha1.ConditionTrue {
				_, _ = fmt.Fprintf(out, "cannot judge %s on %s/%s of %s: %s: %s\n", c.Type, it.Kind, it.ID, it.Target, c.Reason, c.Message)
			}
		}
		for _, p := range it.Problems {
			_, _ = fmt.Fprintf(out, "cannot compute a note of %s/%s of %s: %s\n", it.Kind, it.ID, it.Target, p)
		}
	}
	return nil
}

// conditionNames lists conditions for a table cell; one that could not be
// judged ends with a question mark. "-" when there are none.
func conditionNames(conds []v1alpha1.ObjectCondition) string {
	var names []string
	for _, c := range conds {
		if c.Status == v1alpha1.ConditionTrue {
			names = append(names, c.Type)
		} else {
			names = append(names, c.Type+"?")
		}
	}
	return orDash(strings.Join(names, ","))
}

// printObjectConditions sums up, below the table of one target, the
// conditions its objects have.
func printObjectConditions(cmd *cobra.Command, t v1alpha1.Target) {
	if t.Status == nil || len(t.Status.ObjectConditions) == 0 {
		return
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintln(out, "object conditions (lemano state list "+t.Metadata.Name+" --flagged):")
	for _, c := range t.Status.ObjectConditions {
		name := c.Type
		if c.Status != v1alpha1.ConditionTrue {
			name += "?"
		}
		_, _ = fmt.Fprintf(out, "  %s %s: %d\n", c.Kind, name, c.Count)
	}
}
