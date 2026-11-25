// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) targetEndTrialCommand() *cobra.Command {
	var req v1alpha1.EndTrialRequest
	cmd := &cobra.Command{
		Use:   "end-trial NAME --undo | --keep [--trial ID]",
		Short: "Undo or keep a revert's trial that nothing finished on a target",
		Long: `Finish a trial of lemano revert that a pass found on the host with nothing
left to finish it: its folder is still in /var/lib/lemano/trial, its
timer is gone (a reboot during the window) and the undo the host runs at
boot did not remove it, or the host has no systemd. The target then has
the condition UnfinishedTrial.

--undo runs the trial's own undo script: the files it saved are put back,
checked (sshd -t, visudo -c) before any reload, and the folder is removed.
--keep keeps the files as they are now and removes the folder. Either way
a pass follows, which clears the condition, and the trial's outcome is
recorded when it is in the target's history.

With several unfinished trials, name one with --trial (its ID is in the
condition). Targets are read from the target files, as revert reads them.`,
		Example: `  lemano target end-trial web-07 --undo
  lemano target end-trial web-07 --keep -f targets/`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if req.Undo == req.Keep {
				return usagef("give --undo or --keep")
			}
			req.Name = args[0]
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.EndTrial(cmd.Context(), req)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			line := fmt.Sprintf("Trial %s of %s: %s %s", resp.ID, resp.Target, resp.Action, resp.Result)
			if resp.Reason != "" {
				line += ": " + escapeControl(resp.Reason)
			}
			_, _ = fmt.Fprintln(out, line)
			if resp.Generation != nil {
				_, _ = fmt.Fprintf(out, "Recorded as generation %d.\n", *resp.Generation)
			}
			if resp.After != nil && resp.After.Error != nil {
				return &exitError{code: codeFor(resp.After.Error.Reason), msg: "the pass after it failed: " + resp.After.Error.Message}
			}
			if resp.Result != v1alpha1.ResultApplied {
				return &exitError{code: ExitPartial, msg: "the trial was not finished on the host"}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&req.Undo, "undo", false, "put back the files the trial saved")
	f.BoolVar(&req.Keep, "keep", false, "keep the files as they are and remove the trial's folder")
	f.StringVar(&req.ID, "trial", "", "the trial's ID, when the target has several")
	f.StringVarP(&req.Filename, "filename", "f", "", "target file or directory of target files (default the current directory)")
	return cmd
}
