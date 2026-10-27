// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/store"
)

// revertSummary fills a history line of a revert or a trial: the
// generation it went back to, its changes by result, and a trial's
// outcome: "reverted to 3: 2 applied, 1 skipped".
func revertSummary(gs *v1alpha1.GenerationSummary, g store.Generation) {
	var counts v1alpha1.ChangeCounts
	for _, c := range g.Changes {
		switch c.Result {
		case store.ChangeApplied:
			counts.Applied++
		case store.ChangeSkipped:
			counts.Skipped++
		case store.ChangeFailed:
			counts.Failed++
		default:
			counts.Unknown++
		}
	}
	to := "?"
	if g.Source != nil {
		seq := g.Source.Seq
		gs.Source = &seq
		to = strconv.FormatInt(seq, 10)
	}
	if len(g.Changes) > 0 {
		gs.Changes = &counts
	}
	results := changeCountsText(counts)
	gs.Approval = g.Approval
	approved := ""
	if g.Approval != "" {
		approved = "; approved: " + v1alpha1.ApprovalText(g.Approval)
	}
	defer func() { gs.Summary += approved }()
	if g.Trial == nil {
		gs.Summary = "reverted to " + to + ": " + results
		return
	}
	if g.Trial.Outcome == store.TrialConfirmed && g.Approval != "" {
		approved = " (kept: " + v1alpha1.ApprovalText(g.Approval) + ")"
	}
	gs.Trial = &v1alpha1.TrialRef{ID: g.Trial.ID, Outcome: g.Trial.Outcome, ExpiresAt: g.Trial.ExpiresAt}
	switch g.Trial.Outcome {
	case store.TrialPending:
		gs.Summary = fmt.Sprintf("reverted to %s as a trial until %s: %s", to, g.Trial.ExpiresAt.UTC().Format(time.RFC3339), results)
	case store.TrialConfirmed:
		gs.Summary = "trial of the revert to " + to + " confirmed"
	case store.TrialReverted:
		gs.Summary = "trial of the revert to " + to + " not confirmed: undone by the host"
	case store.TrialUndone:
		gs.Summary = "trial of the revert to " + to + " not kept: undone at once"
	case store.TrialPartlyReverted:
		gs.Summary = "trial of the revert to " + to + " not confirmed: partly undone by the host"
	default:
		gs.Summary = "trial of the revert to " + to + " not confirmed and not undone (the host may have rebooted during the window)"
	}
}

// changeCountsText says change counts in words, leaving out the zeros:
// "2 applied, 1 skipped".
func changeCountsText(c v1alpha1.ChangeCounts) string {
	var parts []string
	for _, p := range []struct {
		n    int
		word string
	}{{c.Applied, "applied"}, {c.Skipped, "skipped"}, {c.Failed, "failed"}, {c.Unknown, "unknown"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.word))
		}
	}
	if len(parts) == 0 {
		return "no change"
	}
	return strings.Join(parts, ", ")
}
