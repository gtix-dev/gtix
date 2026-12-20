package cli

import "github.com/spf13/cobra"

// registered are commands that add themselves from their own file (func init), so that a
// new command needs no edit of Root.
var registered []func() *cobra.Command

func register(cmds ...func() *cobra.Command) { registered = append(registered, cmds...) }
