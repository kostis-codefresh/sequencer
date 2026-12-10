package main

import (
	"fmt"
	"net/http"
	"net/url"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// projectDoc is a project as the server's API returns it.
type projectDoc struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	RepoURL     string    `json:"repo_url"`
	Website     string    `json:"website"`
	Author      string    `json:"author"`
	CreatedAt   time.Time `json:"created_at"`
}

func newProjectCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "project",
		Aliases: []string{"projects"},
		Short:   "Manage projects, which group decisions, specs and epics",
	}
	cmd.AddCommand(
		newProjectListCmd(opts),
		newProjectGetCmd(opts),
		newProjectCreateCmd(opts),
		newProjectUpdateCmd(opts),
		newProjectDeleteCmd(opts),
	)
	return cmd
}

func newProjectListCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List every project, by name",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var resp struct{ Projects []projectDoc }
			if err := newAPIClient(opts).do(http.MethodGet, "/api/projects", nil, &resp); err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 3, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAME\tDESCRIPTION\tAUTHOR\tCREATED")
			for _, p := range resp.Projects {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", p.Name, p.Description, p.Author, p.CreatedAt.Local().Format(time.DateTime))
			}
			return w.Flush()
		},
	}
}

func newProjectGetCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:   "get <name>",
		Short: "Show a project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var p projectDoc
			if err := newAPIClient(opts).do(http.MethodGet, projectPath(args[0]), nil, &p); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(),
				"Name:        %s\nDescription: %s\nRepository:  %s\nWebsite:     %s\nAuthor:      %s\nCreated:     %s\n",
				p.Name, p.Description, p.RepoURL, p.Website, p.Author, p.CreatedAt.Local().Format(time.DateTime))
			return err
		},
	}
}

// projectFields are the optional fields of create and update.
type projectFields struct {
	description, repo, website string
}

func (f *projectFields) addFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.description, "description", "", "short description of the project")
	cmd.Flags().StringVar(&f.repo, "repo", "", "git repository of the project")
	cmd.Flags().StringVar(&f.website, "website", "", "website of the project")
}

func newProjectCreateCmd(opts *options) *cobra.Command {
	var f projectFields
	cmd := &cobra.Command{
		Use:     "create <name> [--description TEXT] [--repo REPO] [--website URL]",
		Short:   "Create a project",
		Example: `  sequencer project create payments --description "Card payments" --repo https://github.com/acme/payments`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			body := map[string]string{"name": args[0], "description": f.description, "repo_url": f.repo, "website": f.website}
			var p projectDoc
			if err := newAPIClient(opts).do(http.MethodPost, "/api/projects", body, &p); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "project %s created\n", p.Name)
			return err
		},
	}
	f.addFlags(cmd)
	return cmd
}

func newProjectUpdateCmd(opts *options) *cobra.Command {
	var f projectFields
	var name string
	cmd := &cobra.Command{
		Use:   "update <name> [--name NEW] [--description TEXT] [--repo REPO] [--website URL]",
		Short: "Change a project you created; only the flags given change",
		Example: `  sequencer project update payments --website https://payments.example.com
  sequencer project update payments --name billing --repo ""`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			body := map[string]string{}
			for flag, field := range map[string]struct{ key, value string }{
				"name":        {"name", name},
				"description": {"description", f.description},
				"repo":        {"repo_url", f.repo},
				"website":     {"website", f.website},
			} {
				if cmd.Flags().Changed(flag) {
					body[field.key] = field.value
				}
			}
			if len(body) == 0 {
				return fmt.Errorf("nothing to change: give at least one of --name, --description, --repo or --website")
			}
			var p projectDoc
			if err := newAPIClient(opts).do(http.MethodPatch, projectPath(args[0]), body, &p); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "project %s updated\n", p.Name)
			return err
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name of the project")
	f.addFlags(cmd)
	return cmd
}

func newProjectDeleteCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <name>",
		Aliases: []string{"rm"},
		Short:   "Delete a project you created (it is marked inactive and hidden; its items are kept)",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			if err := newAPIClient(opts).do(http.MethodDelete, projectPath(args[0]), nil, nil); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "project %s deleted\n", args[0])
			return err
		},
	}
}

// projectPath is the API path of project name, escaped so that a name like
// "../keys" stays one path segment.
func projectPath(name string) string {
	return "/api/projects/" + url.PathEscape(name)
}
