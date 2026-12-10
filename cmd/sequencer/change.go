package main

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// docRef is a linked document as the server's API returns it: a change's
// epic or one of its specs.
type docRef struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

func (d docRef) String() string { return fmt.Sprintf("#%d %s", d.ID, d.Title) }

// changeDoc is a change as the server's API returns it.
type changeDoc struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	Epic      *docRef   `json:"epic"`
	Specs     []docRef  `json:"specs"`
}

func newChangeCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "change",
		Aliases: []string{"changes"},
		Short:   "Manage changes (markdown documents linked to an epic and to specs)",
	}
	cmd.AddCommand(
		newChangeListCmd(opts),
		newChangeGetCmd(opts),
		newChangeCreateCmd(opts),
		newChangeUpdateCmd(opts),
		newChangeDeleteCmd(opts),
	)
	return cmd
}

func newChangeListCmd(opts *options) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:     "list [--project NAME]",
		Aliases: []string{"ls"},
		Short:   "List the changes of a project, or of every project, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := "/api/changes"
			if project != "" {
				path += "?project=" + url.QueryEscape(project)
			}
			var resp struct{ Changes []changeDoc }
			if err := newAPIClient(opts).do(http.MethodGet, path, nil, &resp); err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 3, ' ', 0)
			_, _ = fmt.Fprintln(w, "ID\tPROJECT\tTITLE\tAUTHOR\tCREATED")
			for _, d := range resp.Changes {
				_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", d.ID, d.Project, d.Title, d.Author, d.CreatedAt.Local().Format(time.DateTime))
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&project, "project", os.Getenv("SEQUENCER_PROJECT"), "list only this project's changes (env SEQUENCER_PROJECT)")
	return cmd
}

func newChangeGetCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show a change",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := changeID(args[0])
			if err != nil {
				return err
			}
			var d changeDoc
			if err := newAPIClient(opts).do(http.MethodGet, "/api/changes/"+id, nil, &d); err != nil {
				return err
			}
			epic := "-"
			if d.Epic != nil {
				epic = d.Epic.String()
			}
			specs := "-"
			if len(d.Specs) > 0 {
				s := make([]string, len(d.Specs))
				for i, sp := range d.Specs {
					s[i] = sp.String()
				}
				specs = strings.Join(s, ", ")
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Title:   %s\nProject: %s\nAuthor:  %s\nCreated: %s\nEpic:    %s\nSpecs:   %s\n\n%s\n",
				d.Title, d.Project, d.Author, d.CreatedAt.Local().Format(time.DateTime), epic, specs, d.Content)
			return err
		},
	}
}

func newChangeCreateCmd(opts *options) *cobra.Command {
	var project, title, file string
	var epic int64
	var specs []int64
	cmd := &cobra.Command{
		Use:   "create --project NAME --title TITLE [-f FILE] [--epic ID] [--spec ID]...",
		Short: "Create a change from a markdown file, or from stdin",
		Example: `  sequencer change create --project payments --title "Add retries" -f change.md --epic 3 --spec 4 --spec 5
  cat change.md | sequencer change create --project payments --title "Add retries"`,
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
			body := map[string]any{"project": project, "title": title, "content": content}
			if epic != 0 {
				body["epic_id"] = epic
			}
			if len(specs) > 0 {
				body["spec_ids"] = specs
			}
			var d changeDoc
			if err := newAPIClient(opts).do(http.MethodPost, "/api/changes", body, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "change %d created\n", d.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&project, "project", os.Getenv("SEQUENCER_PROJECT"), "project of the change (required; env SEQUENCER_PROJECT)")
	cmd.Flags().StringVar(&title, "title", "", "title of the change (required)")
	cmd.Flags().StringVarP(&file, "filename", "f", "", `markdown file with the change's content; "-" or omitted reads stdin`)
	cmd.Flags().Int64Var(&epic, "epic", 0, "ID of the epic the change belongs to, in the same project")
	cmd.Flags().Int64SliceVar(&specs, "spec", nil, "ID of a spec the change links to, in the same project (repeatable)")
	_ = cmd.MarkFlagRequired("title")
	return cmd
}

func newChangeUpdateCmd(opts *options) *cobra.Command {
	var title, file string
	var epic int64
	var specs []int64
	var noEpic, noSpecs bool
	cmd := &cobra.Command{
		Use:   "update <id> [--title TITLE] [-f FILE] [--epic ID | --no-epic] [--spec ID... | --no-specs]",
		Short: "Edit a change you created; only the flags given change, and --spec replaces every spec link",
		Example: `  sequencer change update 7 --title "Add retries with backoff"
  sequencer change update 7 -f change-007.md
  sequencer change update 7 --epic 3 --spec 4 --spec 5
  sequencer change update 7 --no-epic --no-specs`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			id, err := changeID(args[0])
			if err != nil {
				return err
			}
			body := map[string]any{}
			if cmd.Flags().Changed("title") {
				body["title"] = title
			}
			switch {
			case cmd.Flags().Changed("epic"):
				body["epic_id"] = epic
			case noEpic:
				body["epic_id"] = 0
			}
			switch {
			case cmd.Flags().Changed("spec"):
				body["spec_ids"] = specs
			case noSpecs:
				body["spec_ids"] = []int64{}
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
				return fmt.Errorf("nothing to change: give --title, -f, --epic, --no-epic, --spec or --no-specs")
			}
			var d changeDoc
			if err := newAPIClient(opts).do(http.MethodPatch, "/api/changes/"+id, body, &d); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "change %d updated\n", d.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "new title of the change")
	cmd.Flags().StringVarP(&file, "filename", "f", "", `markdown file with the change's new content; "-" reads stdin`)
	cmd.Flags().Int64Var(&epic, "epic", 0, "ID of the epic the change now belongs to, in the same project")
	cmd.Flags().BoolVar(&noEpic, "no-epic", false, "unlink the change from its epic")
	cmd.Flags().Int64SliceVar(&specs, "spec", nil, "ID of a spec the change links to, replacing the current links (repeatable)")
	cmd.Flags().BoolVar(&noSpecs, "no-specs", false, "unlink the change from every spec")
	cmd.MarkFlagsMutuallyExclusive("epic", "no-epic")
	cmd.MarkFlagsMutuallyExclusive("spec", "no-specs")
	return cmd
}

func newChangeDeleteCmd(opts *options) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <id>",
		Aliases: []string{"rm"},
		Short:   "Delete a change you created",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.apiKey == "" {
				return errNoAPIKey
			}
			id, err := changeID(args[0])
			if err != nil {
				return err
			}
			if err := newAPIClient(opts).do(http.MethodDelete, "/api/changes/"+id, nil, nil); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "change %s deleted\n", id)
			return err
		},
	}
}

func changeID(arg string) (string, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || id <= 0 {
		return "", fmt.Errorf("invalid change ID %q: must be a positive number", arg)
	}
	return strconv.FormatInt(id, 10), nil
}
