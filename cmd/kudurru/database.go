package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/robertherbaugh/kudurru/internal/central"
)

// newDatabaseCmd groups the commands for the central database (D158).
func newDatabaseCmd(configPath *string) *cobra.Command {
	cmd := &cobra.Command{Use: "database", Short: "Manage the central database"}
	var timeout time.Duration
	migrate := &cobra.Command{
		Use:   "migrate",
		Short: "Change the tables of the central database for this version",
		Long: `Change the tables of the central database (database.dsn) for this version, and
wait until the change is complete. A node does the same in the background when
it starts, so this command is optional: use it to do the work before you start
the nodes, or to measure it on a copy of the database.

Back up the database first. Nodes with an older version can refuse the changed
tables. The change is one transaction: when it stops, the tables stay as they
were. The command connects to the database directly and does not need a server.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if timeout <= 0 {
				return errors.New("--timeout must be positive")
			}
			cfg, err := loadConfig(c, *configPath)
			if err != nil {
				return err
			}
			if !cfg.Database.Enabled() {
				return errors.New("no central database: set database.dsn or KUDURRU_DATABASE__DSN_FILE")
			}
			ctx, cancel := context.WithTimeout(c.Context(), timeout)
			defer cancel()
			start := time.Now()
			elapsed := func() time.Duration { return time.Since(start).Round(time.Second) }
			res, err := central.MigrateDSN(ctx, cfg.Database.DSN, func(step string) {
				_, _ = fmt.Fprintf(c.ErrOrStderr(), "%6s  %s\n", elapsed(), step)
			})
			if err != nil {
				return fmt.Errorf("%w (after %s; the tables did not change)", err, elapsed())
			}
			if len(res.Applied) == 0 {
				_, err = fmt.Fprintf(c.OutOrStdout(), "The tables are current (schema %d).\n", res.SchemaVersion)
				return err
			}
			if _, err = fmt.Fprintf(c.OutOrStdout(), "Changed the tables to schema %d in %s.\n", res.SchemaVersion, elapsed()); err != nil {
				return err
			}
			if n := res.PlaceholderCount(); n > 0 {
				_, err = fmt.Fprintf(c.OutOrStdout(), "Some statistics from 0.1 had no name. They are kept under %d names that start with unknown-.\n", n)
			}
			return err
		},
	}
	migrate.Flags().DurationVar(&timeout, "timeout", central.DefaultMigrateTimeout, "limit for the complete change")
	cmd.AddCommand(migrate)
	return cmd
}
