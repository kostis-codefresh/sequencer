package main

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// decision is a decision as the server's API returns it.
type decision struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

func newDecisionCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "decision",
		Aliases: []string{"decisions"},
		Short:   "Manage decisions (markdown documents shared by all users)",
	}
	cmd.AddCommand(
		newDecisionListCmd(opts),
		newDecisionGetCmd(opts),
		newDecisionCreateCmd(opts),
		newDecisionUpdateCmd(opts),
		newDecisionDeleteCmd(opts),
	)
	return cmd
}

func newDecisionListCmd(opts *options) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:     "list [--project NAME]",
		Aliases: []string{"ls"},
		Short:   "List the decisions of a project, or of every project, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := "/api/decisions"
			if project != "" {
				path += "?project=" + url.QueryEscape(project)
			}
			var resp struct{ Decisions []decision }
			if err := newAPIClient(opts).do(http.MethodGet, path, nil, &resp); err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 3, ' ', 0)
			_, _ = fmt.Fprintln(w, "ID\tPROJECT\tTITLE\tAUTHOR\tCREATED")
			for _, d := range resp.Decisions {
				_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", d.ID, d.Project, d.Title, d.Author, d.CreatedAt.Local().Format(time.DateTime))
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&project, "project", os.Getenv("SEQUENCER_PROJECT"), "list only this project's decisions (env SEQUENCER_PROJECT)")
	return cmd
}

func newDecisionGetCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show a decision",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := decisionID(args[0])
			if err != nil {
				return err
			}
			var d decision
			if err := newAPIClient(opts).do(http.MethodGet, "/api/decisions/"+id, nil, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Title:   %s\nProject: %s\nAuthor:  %s\nCreated: %s\n\n%s\n",
				d.Title, d.Project, d.Author, d.CreatedAt.Local().Format(time.DateTime), d.Content)
			return err
		},
	}
}

func newDecisionCreateCmd(opts *options) *cobra.Command {
	var project, title, file string
	cmd := &cobra.Command{
		Use:   "create --project NAME --title TITLE [-f FILE]",
		Short: "Create a decision from a markdown file, or from stdin",
		Example: `  sequencer decision create --project payments --title "Use Postgres" -f adr-001.md
  cat adr-001.md | sequencer decision create --project payments --title "Use Postgres"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			if project == "" {
				return errNoProject
			}
			content, err := readContent(cmd.InOrStdin(), file)
			if err != nil {
				return err
			}
			var d decision
			body := map[string]string{"project": project, "title": title, "content": content}
			if err := newAPIClient(opts).do(http.MethodPost, "/api/decisions", body, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "decision %d created\n", d.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&project, "project", os.Getenv("SEQUENCER_PROJECT"), "project of the decision (required; env SEQUENCER_PROJECT)")
	cmd.Flags().StringVar(&title, "title", "", "title of the decision (required)")
	cmd.Flags().StringVarP(&file, "filename", "f", "", `markdown file with the decision's content; "-" or omitted reads stdin`)
	_ = cmd.MarkFlagRequired("title")
	return cmd
}

func newDecisionUpdateCmd(opts *options) *cobra.Command {
	var title, file string
	cmd := &cobra.Command{
		Use:   "update <id> [--title TITLE] [-f FILE]",
		Short: "Change the title or content of a decision you created; only the flags given change",
		Example: `  sequencer decision update 7 --title "Use Postgres 17"
  sequencer decision update 7 -f decision-007.md
  cat decision-007.md | sequencer decision update 7 -f -`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			id, err := decisionID(args[0])
			if err != nil {
				return err
			}
			body := map[string]string{}
			if cmd.Flags().Changed("title") {
				body["title"] = title
			}
			// Unlike create, stdin is read only with "-f -", so a title
			// change never waits for input.
			if cmd.Flags().Changed("filename") {
				content, err := readContent(cmd.InOrStdin(), file)
				if err != nil {
					return err
				}
				body["content"] = content
			}
			if len(body) == 0 {
				return fmt.Errorf("nothing to change: give --title or -f")
			}
			var d decision
			if err := newAPIClient(opts).do(http.MethodPatch, "/api/decisions/"+id, body, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "decision %d updated\n", d.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "new title of the decision")
	cmd.Flags().StringVarP(&file, "filename", "f", "", `markdown file with the decision's new content; "-" reads stdin`)
	return cmd
}

func newDecisionDeleteCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <id>",
		Aliases: []string{"rm"},
		Short:   "Delete a decision you created",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			id, err := decisionID(args[0])
			if err != nil {
				return err
			}
			if err := newAPIClient(opts).do(http.MethodDelete, "/api/decisions/"+id, nil, nil); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "decision %s deleted\n", id)
			return err
		},
	}
}

func decisionID(arg string) (string, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || id <= 0 {
		return "", fmt.Errorf("invalid decision ID %q: must be a positive number", arg)
	}
	return strconv.FormatInt(id, 10), nil
}
