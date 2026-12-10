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

// epicDoc is an epic as the server's API returns it.
type epicDoc struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

func newEpicCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "epic",
		Aliases: []string{"epics"},
		Short:   "Manage epics (markdown documents shared by all users)",
	}
	cmd.AddCommand(
		newEpicListCmd(opts),
		newEpicGetCmd(opts),
		newEpicCreateCmd(opts),
		newEpicUpdateCmd(opts),
		newEpicDeleteCmd(opts),
	)
	return cmd
}

func newEpicListCmd(opts *options) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:     "list [--project NAME]",
		Aliases: []string{"ls"},
		Short:   "List the epics of a project, or of every project, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := "/api/epics"
			if project != "" {
				path += "?project=" + url.QueryEscape(project)
			}
			var resp struct{ Epics []epicDoc }
			if err := newAPIClient(opts).do(http.MethodGet, path, nil, &resp); err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 3, ' ', 0)
			_, _ = fmt.Fprintln(w, "ID\tPROJECT\tTITLE\tAUTHOR\tCREATED")
			for _, d := range resp.Epics {
				_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", d.ID, d.Project, d.Title, d.Author, d.CreatedAt.Local().Format(time.DateTime))
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&project, "project", os.Getenv("SEQUENCER_PROJECT"), "list only this project's epics (env SEQUENCER_PROJECT)")
	return cmd
}

func newEpicGetCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show an epic",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := epicID(args[0])
			if err != nil {
				return err
			}
			var d epicDoc
			if err := newAPIClient(opts).do(http.MethodGet, "/api/epics/"+id, nil, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Title:   %s\nProject: %s\nAuthor:  %s\nCreated: %s\n\n%s\n",
				d.Title, d.Project, d.Author, d.CreatedAt.Local().Format(time.DateTime), d.Content)
			return err
		},
	}
}

func newEpicCreateCmd(opts *options) *cobra.Command {
	var project, title, file string
	cmd := &cobra.Command{
		Use:   "create --project NAME --title TITLE [-f FILE]",
		Short: "Create an epic from a markdown file, or from stdin",
		Example: `  sequencer epic create --project payments --title "Use Postgres" -f epic-001.md
  cat epic-001.md | sequencer epic create --project payments --title "Use Postgres"`,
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
			var d epicDoc
			body := map[string]string{"project": project, "title": title, "content": content}
			if err := newAPIClient(opts).do(http.MethodPost, "/api/epics", body, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "epic %d created\n", d.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&project, "project", os.Getenv("SEQUENCER_PROJECT"), "project of the epic (required; env SEQUENCER_PROJECT)")
	cmd.Flags().StringVar(&title, "title", "", "title of the epic (required)")
	cmd.Flags().StringVarP(&file, "filename", "f", "", `markdown file with the epic's content; "-" or omitted reads stdin`)
	_ = cmd.MarkFlagRequired("title")
	return cmd
}

func newEpicUpdateCmd(opts *options) *cobra.Command {
	var title, file string
	cmd := &cobra.Command{
		Use:   "update <id> [--title TITLE] [-f FILE]",
		Short: "Change the title or content of an epic you created; only the flags given change",
		Example: `  sequencer epic update 7 --title "Use Postgres 17"
  sequencer epic update 7 -f epic-007.md
  cat epic-007.md | sequencer epic update 7 -f -`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			id, err := epicID(args[0])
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
			var d epicDoc
			if err := newAPIClient(opts).do(http.MethodPatch, "/api/epics/"+id, body, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "epic %d updated\n", d.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "new title of the epic")
	cmd.Flags().StringVarP(&file, "filename", "f", "", `markdown file with the epic's new content; "-" reads stdin`)
	return cmd
}

func newEpicDeleteCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <id>",
		Aliases: []string{"rm"},
		Short:   "Delete an epic you created",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			id, err := epicID(args[0])
			if err != nil {
				return err
			}
			if err := newAPIClient(opts).do(http.MethodDelete, "/api/epics/"+id, nil, nil); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "epic %s deleted\n", id)
			return err
		},
	}
}

func epicID(arg string) (string, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || id <= 0 {
		return "", fmt.Errorf("invalid epic ID %q: must be a positive number", arg)
	}
	return strconv.FormatInt(id, 10), nil
}
