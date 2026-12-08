package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// newResourceCmd builds a noun command (such as "epic") with placeholder
// list/get/create/delete verbs.
func newResourceCmd(name, alias, short string) *cobra.Command {
	cmd := &cobra.Command{
		Use:     name,
		Aliases: []string{alias},
		Short:   short,
	}
	cmd.AddCommand(
		placeholderCmd(name, "list", []string{"ls"}, cobra.NoArgs),
		placeholderCmd(name, "get", nil, cobra.ExactArgs(1)),
		placeholderCmd(name, "create", nil, cobra.ExactArgs(1)),
		placeholderCmd(name, "delete", []string{"rm"}, cobra.ExactArgs(1)),
	)
	return cmd
}

func placeholderCmd(noun, verb string, aliases []string, args cobra.PositionalArgs) *cobra.Command {
	use := verb
	if verb != "list" {
		use += " <name>"
	}
	return &cobra.Command{
		Use:     use,
		Aliases: aliases,
		Short:   fmt.Sprintf("%s %s (not implemented yet)", verb, noun),
		Args:    args,
		RunE: func(*cobra.Command, []string) error {
			return fmt.Errorf("%q is not implemented yet", noun+" "+verb)
		},
	}
}
