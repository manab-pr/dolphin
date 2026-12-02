package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

func memoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "memory",
		Short: "Manage the copy of notes in Mem0",
		Long: `When DOLPHIN_MEM0_URL is set, the hub keeps a copy of every active note in
Mem0 so that agents can find notes by meaning. The running hub syncs every
minute and right after a note changes; these commands do it by hand.`,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "sync",
		Short: "Copy new notes to Mem0 and remove dismissed and promoted ones",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withMemory(cmd, func(ctx context.Context, app *bootstrap.App) error {
				res, err := app.Notes.SyncMemory(ctx)
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Remembered %d notes, forgot %d.\n", res.Remembered, res.Forgotten)
				return err
			})
		},
	}, &cobra.Command{
		Use:   "resync",
		Short: "Copy every active note to Mem0 again, for example into a new, empty Mem0",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withMemory(cmd, func(ctx context.Context, app *bootstrap.App) error {
				cleared, res, err := app.Notes.ResyncMemory(ctx)
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Cleared %d references; remembered %d notes, forgot %d.\n", cleared, res.Remembered, res.Forgotten)
				return err
			})
		},
	})
	return cmd
}

func withMemory(cmd *cobra.Command, fn func(ctx context.Context, app *bootstrap.App) error) error {
	return withApp(cmd, func(ctx context.Context, app *bootstrap.App) error {
		if !app.Notes.MemoryEnabled() {
			return errors.New(errmsg.Mem0Off)
		}
		if err := app.Migrate(ctx); err != nil {
			return err
		}
		return fn(ctx, app)
	})
}
