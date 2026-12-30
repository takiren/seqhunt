// Package engine defines what a database engine provides to the analysis.
package engine

import (
	"context"

	"github.com/takiren/seqhunt/internal/migration"
	"github.com/takiren/seqhunt/internal/plan"
	"github.com/takiren/seqhunt/internal/seed"
)

// Engine is a kind of database, such as PostgreSQL.
type Engine interface {
	// Name is the name of the engine in sqlc configs.
	Name() string
	// DefaultImage is the container image used unless the user picks one. It is
	// empty if the engine does not run in a container.
	DefaultImage() string
	// DefaultSettings are applied while planning unless the user overrides them.
	// The caller must not modify the map.
	DefaultSettings() map[string]string
	// Start runs a throwaway server. The caller must Close it.
	Start(ctx context.Context, image string) (Server, error)
}

// SeedableEngine is an Engine whose databases are Seeders.
type SeedableEngine interface {
	Engine
	// SeededSettings replace DefaultSettings when the tables are full.
	SeededSettings() map[string]string
}

// Seeder is a Database that can fill its tables with made-up rows.
type Seeder interface {
	// Seed is called after every migration is applied.
	Seed(ctx context.Context, opts seed.Options) (seed.Result, error)
}

// Server holds the databases of one run.
type Server interface {
	// CreateDatabase creates an empty database.
	CreateDatabase(ctx context.Context, name string) (Database, error)
	// Close removes the server. It works even after the context given to Start
	// is canceled.
	Close() error
}

// Database is one database on a Server.
type Database interface {
	migration.Applier
	// NewPlanner is called after every migration is applied. The caller must
	// Close the planner.
	NewPlanner(ctx context.Context, settings map[string]string) (Planner, error)
}

// Planner plans queries without running them.
type Planner interface {
	// Scans returns how query reads each table.
	Scans(ctx context.Context, query string) ([]plan.Scan, error)
	Close()
}
