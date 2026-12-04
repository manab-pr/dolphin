package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

func embeddingsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "embeddings",
		Short: "Manage the vectors that find knowledge and notes by meaning",
		Long: `When DOLPHIN_EMBEDDINGS_MODEL is set, the hub embeds every section of
approved knowledge and every active note, so that search finds them by
meaning as well as by words. The running hub does this every minute and
right after anything changes; sync does it now.`,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "sync",
		Short: "Embed new sections and notes now, and remove vectors no longer needed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withApp(cmd, func(ctx context.Context, app *bootstrap.App) error {
				if !app.Embeddings.Enabled() {
					return errors.New(errmsg.EmbeddingsOff)
				}
				// The index must be current, with every section's key.
				if err := app.Knowledge.ReconcileAll(ctx); err != nil {
					return err
				}
				res, err := app.Embeddings.Sync(ctx)
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Embedded %d texts with %s; %d refused; removed %d vectors.\n",
					res.Embedded, app.Embeddings.Model(), res.Refused, res.Pruned)
				return err
			})
		},
	})
	return cmd
}
