package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

// Build information, set by linker flags.
var (
	Name    = appName
	Version = "not set"
	Commit  = "snapshot"
	Date    = "undefined"
)

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(command.OutOrStdout(), "%s version %s (%s - %s)\n", Name, Version, Commit, Date)
			return err
		},
	}
}
