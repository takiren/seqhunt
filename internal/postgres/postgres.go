// Package postgres runs a throwaway PostgreSQL and asks it for query plans.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tclog "github.com/testcontainers/testcontainers-go/log"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/takiren/seqhunt/internal/migration"
	"github.com/takiren/seqhunt/internal/plan"
)

const (
	username = "postgres"
	// EXPLAIN (GENERIC_PLAN) was added in this version.
	minVersion = 160000
)

// Testcontainers logs its progress to stderr by default. Errors are returned
// anyway, so keep the output of the CLI clean.
func init() { tclog.SetDefault(tclog.NewNoopLogger()) }

// Server is a PostgreSQL container.
type Server struct {
	container *tcpostgres.PostgresContainer
}

// Start runs image. The caller must Close the server.
func Start(ctx context.Context, image string) (*Server, error) {
	container, err := tcpostgres.Run(ctx, image,
		tcpostgres.WithUsername(username),
		tcpostgres.WithDatabase("postgres"),
		tcpostgres.BasicWaitStrategies(),
	)
	// Run can return a container together with an error.
	s := &Server{container: container}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("start %s: %w", image, err), s.Close())
	}
	return s, nil
}

// Close removes the container. It works even after the caller's context is
// canceled.
func (s *Server) Close() error {
	if s.container == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return s.container.Terminate(ctx)
}

// Database is one database on a Server.
type Database struct {
	server *Server
	name   string
}

var _ migration.Applier = (*Database)(nil)

// CreateDatabase creates an empty database.
func (s *Server) CreateDatabase(ctx context.Context, name string) (*Database, error) {
	if err := s.exec(ctx, "createdb", "-U", username, name); err != nil {
		return nil, fmt.Errorf("create database: %w", err)
	}
	return &Database{server: s, name: name}, nil
}

// Apply implements migration.Applier.
//
// It uses the psql in the container, because psql splits statements correctly
// and runs each on its own. CREATE INDEX CONCURRENTLY, which is common in
// migrations, fails when a driver sends a whole file at once.
func (d *Database) Apply(ctx context.Context, script migration.Script) error {
	const path = "/tmp/seqhunt.sql"
	if err := d.server.container.CopyToContainer(ctx, []byte(script.SQL), path, 0o644); err != nil {
		return err
	}
	return d.server.exec(ctx, "psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-U", username, "-d", d.name, "-f", path)
}

func (s *Server) exec(ctx context.Context, cmd ...string) error {
	code, reader, err := s.container.Exec(ctx, cmd,
		tcexec.Multiplexed(), tcexec.WithEnv([]string{"PGCLIENTENCODING=UTF8"}))
	if err != nil {
		return err
	}
	out, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%s exited with %d: %s", cmd[0], code, strings.TrimSpace(string(out)))
	}
	return nil
}

// Planner plans queries on one database without running them.
type Planner struct {
	conn    *pgx.Conn
	indexes plan.Indexes
}

// NewPlanner connects to the database and applies settings to the session.
func (d *Database) NewPlanner(ctx context.Context, settings map[string]string) (*Planner, error) {
	uri, err := d.server.container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return nil, err
	}
	config, err := pgx.ParseConfig(uri)
	if err != nil {
		return nil, err
	}
	config.Database = d.name
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	p := &Planner{conn: conn}
	if err := p.prepare(ctx, settings); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// Close closes the connection.
func (p *Planner) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = p.conn.Close(ctx)
}

func (p *Planner) prepare(ctx context.Context, settings map[string]string) error {
	var version int
	if err := p.conn.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		return err
	}
	if version < minVersion {
		return fmt.Errorf("PostgreSQL %d is too old: version 16 or later is required", version/10000)
	}

	// Read the indexes before applying settings, which may affect this query.
	rows, err := p.conn.Query(ctx, `
		SELECT c.relname,
		       am.amname = 'btree',
		       i.indpred IS NOT NULL,
		       CASE WHEN i.indkey[0] <> 0 THEN pg_get_indexdef(i.indexrelid, 1, true) ELSE '' END
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_am am ON am.oid = c.relam`)
	if err != nil {
		return err
	}
	p.indexes = plan.Indexes{}
	var name string
	var index plan.Index
	_, err = pgx.ForEachRow(rows, []any{&name, &index.BTree, &index.Partial, &index.LeadingColumn}, func() error {
		p.indexes[name] = append(p.indexes[name], index)
		return nil
	})
	if err != nil {
		return err
	}

	for name, value := range settings {
		if _, err := p.conn.Exec(ctx, "SELECT set_config($1, $2, false)", name, value); err != nil {
			return fmt.Errorf("setting %s=%s: %w", name, value, err)
		}
	}
	return nil
}

// Scans plans query and returns how it reads each table. The query is never
// executed, so this is safe for INSERT, UPDATE and DELETE as well.
func (p *Planner) Scans(ctx context.Context, query string) ([]plan.Scan, error) {
	// GENERIC_PLAN accepts $1 without a value, but only in the simple protocol.
	results, err := p.conn.PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, FORMAT JSON) "+query).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(results) != 1 || len(results[0].Rows) != 1 {
		return nil, errors.New("unexpected EXPLAIN output")
	}
	var explained []struct {
		Plan plan.Node
	}
	if err := json.Unmarshal(results[0].Rows[0][0], &explained); err != nil {
		return nil, fmt.Errorf("EXPLAIN output: %w", err)
	}
	var scans []plan.Scan
	for _, e := range explained {
		scans = append(scans, plan.Scans(e.Plan, p.indexes)...)
	}
	return scans, nil
}
