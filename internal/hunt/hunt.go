// Package hunt runs the whole analysis: sqlc config in, report out.
package hunt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"

	"github.com/takiren/seqhunt/internal/migration"
	"github.com/takiren/seqhunt/internal/postgres"
	"github.com/takiren/seqhunt/internal/report"
	"github.com/takiren/seqhunt/internal/sqlc"
)

// DefaultImage is the PostgreSQL image used unless the user picks one.
const DefaultImage = "postgres:18-alpine"

// defaultSettings makes the planner avoid sequential scans. The tables are
// empty, so it would otherwise prefer them even when a good index exists. What
// is still scanned sequentially has no usable index.
var defaultSettings = map[string]string{"enable_seqscan": "off"}

// Options configures Run.
type Options struct {
	ConfigPath string
	SQLCPath   string
	Image      string
	Settings   map[string]string // overrides defaultSettings
	Migrations migration.Format
	Warnings   io.Writer
}

type target struct {
	scripts []migration.Script
	queries []sqlc.Query
}

// Run analyzes every PostgreSQL package in the sqlc config.
func Run(ctx context.Context, opts Options) (*report.Report, error) {
	// Do everything that can fail cheaply before starting a container.
	targets, err := load(ctx, opts)
	if err != nil {
		return nil, err
	}

	rep := &report.Report{Image: opts.Image, Settings: maps.Clone(defaultSettings), Queries: []report.Query{}}
	maps.Copy(rep.Settings, opts.Settings)

	server, err := postgres.Start(ctx, opts.Image)
	if err != nil {
		return nil, err
	}
	defer func() {
		// The report is still good, and Testcontainers' reaper cleans up later.
		if err := server.Close(); err != nil {
			_, _ = fmt.Fprintf(opts.Warnings, "warning: could not remove the container: %v\n", err)
		}
	}()

	for i, t := range targets {
		// Packages have separate schemas, so each gets its own database.
		if err := analyze(ctx, server, fmt.Sprintf("seqhunt_%d", i), t, rep); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

func load(ctx context.Context, opts Options) ([]target, error) {
	config, err := sqlc.LoadConfig(opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	var targets []target
	for i, pkg := range config.SQL {
		if pkg.Engine != "postgresql" {
			_, _ = fmt.Fprintf(opts.Warnings, "warning: skipped sql[%d]: engine %q is not supported yet\n", i, pkg.Engine)
			continue
		}
		files, err := config.SchemaFiles(pkg)
		if err != nil {
			return nil, fmt.Errorf("sql[%d]: %w", i, err)
		}
		var t target
		if t.scripts, err = migration.Load(files, opts.Migrations); err != nil {
			return nil, fmt.Errorf("sql[%d]: %w", i, err)
		}
		if len(t.scripts) == 0 {
			return nil, fmt.Errorf("sql[%d]: no migration to apply in the schema files: check --migration-format", i)
		}
		if t.queries, err = config.Queries(ctx, opts.SQLCPath, pkg); err != nil {
			return nil, fmt.Errorf("sql[%d]: %w", i, err)
		}
		targets = append(targets, t)
	}
	if len(targets) == 0 {
		return nil, errors.New("the sqlc config has no postgresql package")
	}
	return targets, nil
}

func analyze(ctx context.Context, server *postgres.Server, database string, t target, rep *report.Report) error {
	db, err := server.CreateDatabase(ctx, database)
	if err != nil {
		return err
	}
	if err := migration.Run(ctx, db, t.scripts); err != nil {
		return err
	}
	planner, err := db.NewPlanner(ctx, rep.Settings)
	if err != nil {
		return err
	}
	defer planner.Close()

	for _, q := range t.queries {
		result := report.Query{Name: q.Name, File: q.Filename, Command: q.Command, SQL: q.Text}
		scans, err := planner.Scans(ctx, q.Text)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// One bad query should not hide the results of the others.
			result.Error = err.Error()
		}
		result.Scans = scans
		rep.Add(result)
	}
	return nil
}
