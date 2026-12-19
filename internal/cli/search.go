package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"gtix.dev/internal/render"
	"gtix.dev/internal/ticket"
)

func searchCmd() *cobra.Command {
	var limit int
	var openOnly bool
	c := &cobra.Command{
		Use:   "search <words>...",
		Short: "Find tickets of any status and scope by text in id, title, labels, description and log",
		Long: `Finds every ticket that matches all the words: text anywhere in its id, title, labels,
description, acceptance criteria or log (handoffs too), or @person, #label, type:bug, p1.
Every status and scope is searched; the best matches come first (id and title before the
text), each with where it matched.

  gtix.dev search merge lock
  gtix.dev search @ses_1 #review-finding`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			sn, a, err := loadView(s)
			if err != nil {
				return err
			}
			hits := ticket.Search(sn.Tickets, sn.Logs, strings.Join(args, " "))
			if openOnly {
				var keep []ticket.Hit
				for _, h := range hits {
					if h.T.Status != ticket.Closed {
						keep = append(keep, h)
					}
				}
				hits = keep
			}
			total := len(hits)
			if limit > 0 && len(hits) > limit {
				hits = hits[:limit]
			}
			if jsonOut {
				type row struct {
					ticket.JSON
					Score int      `json:"score"`
					Where []string `json:"matched_in"`
				}
				out := []row{}
				for _, h := range hits {
					out = append(out, row{h.T.JSON(), h.Score, h.Where})
				}
				return printJSON(out)
			}
			if total == 0 {
				return errors.New("no ticket matches")
			}
			for _, h := range hits {
				fmt.Printf("%s%s  (%s)\n", render.Line(h.T), render.ScopeTag(h.T, a.View), strings.Join(h.Where, ", "))
			}
			if total > len(hits) {
				fmt.Printf("… %d more (-n 0 for all)\n", total-len(hits))
			}
			return nil
		},
	}
	c.Flags().IntVarP(&limit, "limit", "n", 20, "most results to show (0 = all)")
	c.Flags().BoolVar(&openOnly, "open", false, "only tickets that are not closed")
	return c
}
