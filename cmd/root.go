// Package cmd defines the seqhunt command line.
package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

// NewRootCmd builds a fresh command tree, so that tests can run it in process.
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:          "seqhunt",
		Short:        "Find sqlc queries that cannot use an index",
		SilenceUsage: true,
	}
	root.AddCommand(newExecuteCmd())
	return root
}

// Execute runs seqhunt and returns the process exit code.
func Execute() int {
	// Cancel on a signal instead of dying, so that the container is removed.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := NewRootCmd().ExecuteContext(ctx); err != nil {
		return 1
	}
	return 0
}
