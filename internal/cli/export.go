package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/export"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

func init() { register(exportCmd) }

func exportCmd() *cobra.Command {
	var format, outPath, project string
	var closed bool
	c := &cobra.Command{
		Use:   "export",
		Short: "Write the tickets of the scope as JSON (for import), Markdown or a static HTML page",
		Long: `Export writes the tickets of the scope (-A for every scope, --scope for another one)
to stdout or to a file (-o). Like list, it leaves closed tickets out unless -c is given;
the counts, the critical path and the epic progress always come from the whole plan.

  json   every field and the whole log of each ticket: "gtix import" reads it back
  md     a Markdown document: counts, then the tickets by status
  html   one self-contained page (no scripts, nothing loaded from elsewhere) to open in a
         browser or publish: counts, the tickets by status, the critical path, the epics`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			sn, a, err := loadView(s)
			if err != nil {
				return err
			}
			var ts []*ticket.Ticket
			for _, t := range sn.Tickets {
				if a.View.Shows(t) && (closed || t.Status != ticket.Closed) {
					ts = append(ts, t)
				}
			}
			if project == "" {
				project = projectName()
			}
			// Render it whole first: a failure leaves no half-written file behind.
			var b bytes.Buffer
			d := export.Data{Project: project, Generated: time.Now(), Tickets: ts, Logs: sn.Logs, Analysis: a}
			if err := export.Write(&b, format, d); err != nil {
				return err
			}
			if outPath == "" || outPath == "-" {
				_, err := os.Stdout.Write(b.Bytes())
				return err
			}
			if err := os.WriteFile(outPath, b.Bytes(), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "gtix: exported %d ticket(s) to %s\n", len(ts), outPath)
			return nil
		},
	}
	c.Flags().StringVarP(&format, "format", "f", "json", "json, md or html")
	c.Flags().StringVarP(&outPath, "output", "o", "", "write to this file instead of stdout")
	c.Flags().BoolVarP(&closed, "closed", "c", false, "include closed tickets")
	c.Flags().StringVar(&project, "title", "", "project name in the md and html title (default: the repository's directory name)")
	_ = c.RegisterFlagCompletionFunc("format", cobra.FixedCompletions(export.Formats, cobra.ShellCompDirectiveNoFileComp))
	return c
}

// projectName names the project after the code repository's directory, or the current
// directory when there is none (a plain GTIX_DIR store outside git).
func projectName() string {
	if root, err := store.CodeRoot(); err == nil && root != "" {
		return filepath.Base(root)
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Base(wd)
	}
	return "gtix"
}
