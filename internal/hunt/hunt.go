// Package hunt runs the whole analysis: sqlc config in, report out.
package hunt

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/takiren/seqhunt/internal/engine"
	"github.com/takiren/seqhunt/internal/migration"
	"github.com/takiren/seqhunt/internal/mysql"
	"github.com/takiren/seqhunt/internal/postgres"
	"github.com/takiren/seqhunt/internal/report"
	"github.com/takiren/seqhunt/internal/seed"
	"github.com/takiren/seqhunt/internal/sqlc"
	"github.com/takiren/seqhunt/internal/sqlite"
)

// To support a new engine, add it here.
var engines = []engine.Engine{postgres.Engine{}, mysql.Engine{}, sqlite.Engine{}}

// Engines lists the engines by their names in sqlc configs.
func Engines() []string {
	var names []string
	for _, e := range engines {
		names = append(names, e.Name())
	}
	return names
}

func findEngine(name string) engine.Engine {
	for _, e := range engines {
		if e.Name() == name {
			return e
		}
	}
	return nil
}

// Options configures Run.
type Options struct {
	ConfigPath string
	SQLCPath   string
	Engine     string            // analyze only this engine, or all if empty
	Image      string            // overrides the default image of the engine
	Settings   map[string]string // overrides the default settings of the engine
	Seed       seed.Options      // leaves the tables empty if Rows is 0
	Migrations migration.Format
	Warnings   io.Writer
}

type target struct {
	engine  engine.Engine
	scripts []migration.Script
	queries []sqlc.Query
}

// Run analyzes every package in the sqlc config.
func Run(ctx context.Context, opts Options) (*report.Report, error) {
	if opts.Engine != "" && findEngine(opts.Engine) == nil {
		return nil, fmt.Errorf("unknown engine %q: want one of %s", opts.Engine, strings.Join(Engines(), ", "))
	}
	// Do everything that can fail cheaply before starting a container.
	targets, err := load(ctx, opts)
	if err != nil {
		return nil, err
	}

	r := &runner{
		opts:    opts,
		report:  &report.Report{Engines: []report.Engine{}, Queries: []report.Query{}},
		servers: map[string]running{},
		seeded:  map[string]bool{},
	}
	defer r.close()
	for i, t := range targets {
		// Packages have separate schemas, so each gets its own database.
		if err := r.analyze(ctx, fmt.Sprintf("seqhunt_%d", i), t); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(opts.Seed.Tables)) {
		if !r.seeded[name] {
			return nil, fmt.Errorf("--seed-table: there is no table %q", name)
		}
	}
	return r.report, nil
}

func load(ctx context.Context, opts Options) ([]target, error) {
	config, err := sqlc.LoadConfig(opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	var targets []target
	for i, pkg := range config.SQL {
		if opts.Engine != "" && pkg.Engine != opts.Engine {
			continue
		}
		e := findEngine(pkg.Engine)
		if e == nil {
			_, _ = fmt.Fprintf(opts.Warnings, "warning: skipped sql[%d]: engine %q is not supported yet\n", i, pkg.Engine)
			continue
		}
		files, err := config.SchemaFiles(pkg)
		if err != nil {
			return nil, fmt.Errorf("sql[%d]: %w", i, err)
		}
		t := target{engine: e}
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
		return nil, errors.New("the sqlc config has no package to analyze")
	}
	return targets, checkOverrides(targets, opts)
}

// checkOverrides rejects flags that do not make sense for the engines in use.
func checkOverrides(targets []target, opts Options) error {
	if opts.Seed.Rows > 0 {
		for _, t := range targets {
			if _, ok := t.engine.(engine.SeedableEngine); !ok {
				return fmt.Errorf("--seed-rows does not support %s yet: pick another engine with --engine", t.engine.Name())
			}
		}
	}
	if opts.Image == "" && len(opts.Settings) == 0 {
		return nil
	}
	first := targets[0].engine
	for _, t := range targets {
		if t.engine.Name() != first.Name() {
			return errors.New("--image and --set apply to one engine, but the sqlc config has several: pick one with --engine")
		}
	}
	if opts.Image != "" && first.DefaultImage() == "" {
		return fmt.Errorf("--image does not apply to %s, which needs no container", first.Name())
	}
	return nil
}

// running is a started server with the settings to plan with.
type running struct {
	engine.Server
	settings map[string]string
}

type runner struct {
	opts    Options
	report  *report.Report
	servers map[string]running // by engine name
	seeded  map[string]bool    // the names in Options.Seed.Tables that exist
}

// server starts the server of an engine when a package first needs it.
func (r *runner) server(ctx context.Context, e engine.Engine) (running, error) {
	if s, ok := r.servers[e.Name()]; ok {
		return s, nil
	}
	image := cmp.Or(r.opts.Image, e.DefaultImage())
	settings := map[string]string{}
	if s, ok := e.(engine.SeedableEngine); ok && r.opts.Seed.Rows > 0 {
		maps.Copy(settings, s.SeededSettings())
	} else {
		maps.Copy(settings, e.DefaultSettings())
	}
	maps.Copy(settings, r.opts.Settings)

	started, err := e.Start(ctx, image)
	if err != nil {
		return running{}, err
	}
	s := running{Server: started, settings: settings}
	r.servers[e.Name()] = s
	r.report.Engines = append(r.report.Engines, report.Engine{
		Name: e.Name(), Image: image, Settings: settings,
		SeedRows: r.opts.Seed.Rows, SeedTables: r.opts.Seed.Tables,
	})
	return s, nil
}

func (r *runner) close() {
	for name, s := range r.servers {
		// The report is still good, and Testcontainers' reaper cleans up later.
		if err := s.Close(); err != nil {
			_, _ = fmt.Fprintf(r.opts.Warnings, "warning: could not clean up %s: %v\n", name, err)
		}
	}
}

func (r *runner) seed(ctx context.Context, db engine.Database) error {
	seeder, ok := db.(engine.Seeder)
	if !ok {
		return errors.New("the engine cannot seed") // checkOverrides prevents this
	}
	result, err := seeder.Seed(ctx, r.opts.Seed)
	for _, name := range result.Tables {
		r.seeded[name] = true
	}
	for _, w := range result.Warnings {
		_, _ = fmt.Fprintf(r.opts.Warnings, "warning: seed: %s\n", w)
	}
	return err
}

func (r *runner) analyze(ctx context.Context, database string, t target) error {
	server, err := r.server(ctx, t.engine)
	if err != nil {
		return err
	}
	db, err := server.CreateDatabase(ctx, database)
	if err != nil {
		return err
	}
	if err := migration.Run(ctx, db, t.scripts); err != nil {
		return err
	}
	if r.opts.Seed.Rows > 0 {
		if err := r.seed(ctx, db); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
	}
	planner, err := db.NewPlanner(ctx, server.settings)
	if err != nil {
		return err
	}
	defer planner.Close()

	for _, q := range t.queries {
		result := report.Query{Engine: t.engine.Name(), Name: q.Name, File: q.Filename, Command: q.Command, SQL: q.Text}
		scans, err := planner.Scans(ctx, q.Text)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// One bad query should not hide the results of the others.
			result.Error = err.Error()
		}
		result.Scans = scans
		r.report.Add(result)
	}
	return nil
}
