package cli

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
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

  gtix link gt-1a2b3c HEAD '#42'`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			var refs []string
			for _, r := range args[1:] {
				r = strings.TrimSpace(r)
				sha, err := coderepo.ResolveCommit(r)
				switch {
				case strings.HasPrefix(r, "#") || strings.HasPrefix(r, "!") || strings.Contains(r, "#"):
					if !prRef.MatchString(r) {
						return fmt.Errorf("%q is not a pull request (#123, owner/repo#123)", r)
					}
				case err == nil: // a commit, also when it is all digits
					r = sha
				case prRef.MatchString(r):
					r = "#" + r
				case urlRef.MatchString(r):
				default:
					return err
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
		if shaRef.MatchString(l) && !coderepo.OnCurrentBranch(l) {
			fmt.Fprintf(os.Stderr, "gtix: note: %s: linked commit %s is not on the current branch (%s)\n", id, l[:12], coderepo.Branch())
		}
	}
}
