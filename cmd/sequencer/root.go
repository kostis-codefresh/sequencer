package main

import "github.com/spf13/cobra"

// newRootCmd builds the sequencer command tree: sequencer <noun> <verb>.
func newRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "sequencer",
		Short:        "Run and manage sequencer tasks, decisions, specs and epics",
		SilenceUsage: true,
	}
	cmd.AddCommand(
		newTaskCmd(),
		newResourceCmd("decision", "decisions", "Manage decisions"),
		newResourceCmd("spec", "specs", "Manage specs"),
		newResourceCmd("epic", "epics", "Manage epics"),
	)
	return cmd
}
