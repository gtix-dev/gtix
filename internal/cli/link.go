package cli

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"gtix.dev/internal/render"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

var (
	prRef  = regexp.MustCompile(`^(#|!)?\d+$|^[\w.-]+/[\w.-]+#\d+$`)
	urlRef = regexp.MustCompile(`^https?://\S+$`)
	shaRef = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

func linkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "link <id> <commit|PR|url>...",
		Short: "Link commits, PRs or URLs to a ticket: show lists them, approve checks the commits",
		Long: `Records where the work of a ticket is: a commit of this repository (any name git knows: a hash,
a branch, HEAD), a pull request (#123, owner/repo#123) or a URL. show lists them; approve
warns when a linked commit is not on the current branch yet.

  gtix.dev link td-1a2b3c HEAD '#6283'`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			var refs []string
			for _, r := range args[1:] {
				r = strings.TrimSpace(r)
				switch {
				case prRef.MatchString(r):
					if !strings.ContainsAny(r[:1], "#!") && !strings.Contains(r, "/") {
						r = "#" + r
					}
				case urlRef.MatchString(r):
				default:
					sha, err := store.ResolveCommit(r)
					if err != nil {
						return err
					}
					r = sha
				}
				refs = append(refs, ticket.Clean(r, false))
			}
			s, err := open()
			if err != nil {
				return err
			}
			t, err := change(s, args[0], "link", func(t *ticket.Ticket) ([]ticket.Entry, error) {
				var es []ticket.Entry
				for _, r := range refs {
					es = append(es, entry(t.ID, ticket.KindLink, r))
				}
				return es, nil
			})
			if err != nil {
				return err
			}
			fmt.Println(render.Line(t))
			return nil
		},
	}
}

// warnUnmerged says which linked commits of a ticket are not on the current branch.
func warnUnmerged(s *store.Store, id string) {
	log, err := s.Log(id)
	if err != nil {
		return
	}
	for _, l := range render.Links(log) {
		if shaRef.MatchString(l) && !store.OnCurrentBranch(l) {
			fmt.Fprintf(os.Stderr, "gtix: note: %s: linked commit %s is not on the current branch (%s)\n", id, l[:12], store.CodeBranch())
		}
	}
}
