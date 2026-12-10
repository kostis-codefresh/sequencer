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

// specDoc is a spec as the server's API returns it.
type specDoc struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

func newSpecCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "spec",
		Aliases: []string{"specs"},
		Short:   "Manage specs (markdown documents shared by all users)",
	}
	cmd.AddCommand(
		newSpecListCmd(opts),
		newSpecGetCmd(opts),
		newSpecCreateCmd(opts),
		newSpecUpdateCmd(opts),
		newSpecDeleteCmd(opts),
	)
	return cmd
}

func newSpecListCmd(opts *options) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:     "list [--project NAME]",
		Aliases: []string{"ls"},
		Short:   "List the specs of a project, or of every project, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := "/api/specs"
			if project != "" {
				path += "?project=" + url.QueryEscape(project)
			}
			var resp struct{ Specs []specDoc }
			if err := newAPIClient(opts).do(http.MethodGet, path, nil, &resp); err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 3, ' ', 0)
			_, _ = fmt.Fprintln(w, "ID\tPROJECT\tTITLE\tAUTHOR\tCREATED")
			for _, d := range resp.Specs {
				_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", d.ID, d.Project, d.Title, d.Author, d.CreatedAt.Local().Format(time.DateTime))
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&project, "project", os.Getenv("SEQUENCER_PROJECT"), "list only this project's specs (env SEQUENCER_PROJECT)")
	return cmd
}

func newSpecGetCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show a spec",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := specID(args[0])
			if err != nil {
				return err
			}
			var d specDoc
			if err := newAPIClient(opts).do(http.MethodGet, "/api/specs/"+id, nil, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Title:   %s\nProject: %s\nAuthor:  %s\nCreated: %s\n\n%s\n",
				d.Title, d.Project, d.Author, d.CreatedAt.Local().Format(time.DateTime), d.Content)
			return err
		},
	}
}

func newSpecCreateCmd(opts *options) *cobra.Command {
	var project, title, file string
	cmd := &cobra.Command{
		Use:   "create --project NAME --title TITLE [-f FILE]",
		Short: "Create a spec from a markdown file, or from stdin",
		Example: `  sequencer spec create --project payments --title "Use Postgres" -f spec-001.md
  cat spec-001.md | sequencer spec create --project payments --title "Use Postgres"`,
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
			var d specDoc
			body := map[string]string{"project": project, "title": title, "content": content}
			if err := newAPIClient(opts).do(http.MethodPost, "/api/specs", body, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "spec %d created\n", d.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&project, "project", os.Getenv("SEQUENCER_PROJECT"), "project of the spec (required; env SEQUENCER_PROJECT)")
	cmd.Flags().StringVar(&title, "title", "", "title of the spec (required)")
	cmd.Flags().StringVarP(&file, "filename", "f", "", `markdown file with the spec's content; "-" or omitted reads stdin`)
	_ = cmd.MarkFlagRequired("title")
	return cmd
}

func newSpecUpdateCmd(opts *options) *cobra.Command {
	var title, file string
	cmd := &cobra.Command{
		Use:   "update <id> [--title TITLE] [-f FILE]",
		Short: "Change the title or content of a spec you created; only the flags given change",
		Example: `  sequencer spec update 7 --title "Use Postgres 17"
  sequencer spec update 7 -f spec-007.md
  cat spec-007.md | sequencer spec update 7 -f -`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			id, err := specID(args[0])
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
			var d specDoc
			if err := newAPIClient(opts).do(http.MethodPatch, "/api/specs/"+id, body, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "spec %d updated\n", d.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "new title of the spec")
	cmd.Flags().StringVarP(&file, "filename", "f", "", `markdown file with the spec's new content; "-" reads stdin`)
	return cmd
}

func newSpecDeleteCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <id>",
		Aliases: []string{"rm"},
		Short:   "Delete a spec you created",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			id, err := specID(args[0])
			if err != nil {
				return err
			}
			if err := newAPIClient(opts).do(http.MethodDelete, "/api/specs/"+id, nil, nil); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "spec %s deleted\n", id)
			return err
		},
	}
}

func specID(arg string) (string, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || id <= 0 {
		return "", fmt.Errorf("invalid spec ID %q: must be a positive number", arg)
	}
	return strconv.FormatInt(id, 10), nil
}
