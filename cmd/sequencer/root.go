package main

import (
	"cmp"
	"os"

	"github.com/spf13/cobra"
)

const defaultServer = "http://localhost:8080"

// options are the global flags, shared by every command.
type options struct {
	server string
	apiKey string
}

// newRootCmd builds the sequencer command tree: sequencer <noun> <verb>.
func newRootCmd() *cobra.Command {
	var opts options
	cmd := &cobra.Command{
		Use:          "sequencer",
		Short:        "Run and manage sequencer tasks, projects, decisions, specs, epics and changes",
		SilenceUsage: true,
	}
	cmd.PersistentFlags().StringVar(&opts.server, "server", cmp.Or(os.Getenv("SEQUENCER_URL"), defaultServer),
		"sequencer server URL (env SEQUENCER_URL)")
	cmd.PersistentFlags().StringVar(&opts.apiKey, "api-key", os.Getenv("SEQUENCER_API_KEY"),
		"API key, created on the server's API keys page (env SEQUENCER_API_KEY)")
	cmd.AddCommand(
		newTaskCmd(),
		newProjectCmd(&opts),
		newDecisionCmd(&opts),
		newSpecCmd(&opts),
		newEpicCmd(&opts),
		newChangeCmd(&opts),
	)
	return cmd
}
