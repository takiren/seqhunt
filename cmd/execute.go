package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/takiren/seqhunt/internal/hunt"
	"github.com/takiren/seqhunt/internal/migration"
	"github.com/takiren/seqhunt/internal/report"
)

func newExecuteCmd() *cobra.Command {
	var (
		opts            hunt.Options
		settings        []string
		seedTables      []string
		migrationFormat string
		format          string
		output          string
	)

	c := &cobra.Command{
		Use:   "execute",
		Short: "Explain every query and report how it reads each table",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Reject bad flags before starting a container.
			renderer, err := report.NewRenderer(format)
			if err != nil {
				return err
			}
			if opts.Migrations, err = migration.New(migrationFormat); err != nil {
				return err
			}
			if opts.Settings, err = parseSettings(settings); err != nil {
				return err
			}
			if opts.Seed.Rows < 0 || cmd.Flags().Changed("seed-rows") && opts.Seed.Rows == 0 {
				return fmt.Errorf("invalid --seed-rows %d: want at least 1", opts.Seed.Rows)
			}
			if len(seedTables) > 0 && opts.Seed.Rows == 0 {
				return errors.New("--seed-table needs --seed-rows, which sets the rows of all other tables")
			}
			if opts.Seed.Tables, err = parseSeedTables(seedTables); err != nil {
				return err
			}
			opts.Warnings = cmd.ErrOrStderr()

			rep, err := hunt.Run(cmd.Context(), opts)
			if err != nil {
				return err
			}

			// Render fully first, so that a failure never truncates the output file.
			var buf bytes.Buffer
			if err := renderer.Render(&buf, rep); err != nil {
				return err
			}
			if output == "" {
				_, err = cmd.OutOrStdout().Write(buf.Bytes())
			} else {
				err = os.WriteFile(output, buf.Bytes(), 0o644)
			}
			if err != nil {
				return err
			}

			if n := rep.Summary.Error; n > 0 {
				return fmt.Errorf("%d queries could not be analyzed, see the report", n)
			}
			return nil
		},
	}

	f := c.Flags()
	f.StringVarP(&opts.ConfigPath, "input", "i", "", "sqlc config file (default: sqlc.yaml, sqlc.yml or sqlc.json in the current directory)")
	f.StringVarP(&format, "format", "f", "markdown", "report format: "+strings.Join(report.Formats(), ", "))
	f.StringVarP(&output, "output", "o", "", "report file (default: stdout)")
	f.StringVar(&opts.Engine, "engine", "", "analyze only packages of this engine: "+strings.Join(hunt.Engines(), ", "))
	f.StringVar(&opts.Image, "image", "", "database image, which overrides the default of the engine")
	f.StringArrayVar(&settings, "set", nil, "database setting used while planning, as name=value; repeatable")
	f.IntVar(&opts.Seed.Rows, "seed-rows", 0, "fill every table with this many made-up rows, and report the plans chosen for them (postgresql only)")
	f.StringArrayVar(&seedTables, "seed-table", nil, "rows of one table, as name=rows, which overrides --seed-rows; repeatable")
	f.StringVar(&migrationFormat, "migration-format", migration.Auto, "schema file format: "+strings.Join(migration.Names(), ", "))
	f.StringVar(&opts.SQLCPath, "sqlc", "sqlc", "sqlc executable")
	return c
}

func parseSeedTables(args []string) (map[string]int, error) {
	tables := make(map[string]int, len(args))
	for _, arg := range args {
		name, value, _ := strings.Cut(arg, "=")
		name = strings.TrimSpace(name)
		rows, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || rows < 0 || name == "" {
			return nil, fmt.Errorf("invalid --seed-table %q: want name=rows", arg)
		}
		tables[name] = rows
	}
	return tables, nil
}

func parseSettings(args []string) (map[string]string, error) {
	settings := make(map[string]string, len(args))
	for _, arg := range args {
		name, value, ok := strings.Cut(arg, "=")
		name = strings.ToLower(strings.TrimSpace(name))
		if !ok || name == "" {
			return nil, fmt.Errorf("invalid --set %q: want name=value", arg)
		}
		settings[name] = strings.TrimSpace(value)
	}
	return settings, nil
}
