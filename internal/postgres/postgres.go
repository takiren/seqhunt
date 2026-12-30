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

	"github.com/takiren/seqhunt/internal/engine"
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

// Engine is the PostgreSQL engine.
type Engine struct{}

var _ engine.Engine = Engine{}

func (Engine) Name() string         { return "postgresql" }
func (Engine) DefaultImage() string { return "postgres:18-alpine" }

// DefaultSettings makes the planner avoid sequential scans. The tables are
// empty, so it would otherwise prefer them even when a good index exists. What
// is still scanned sequentially has no usable index.
func (Engine) DefaultSettings() map[string]string {
	return map[string]string{"enable_seqscan": "off"}
}

type server struct {
	container *tcpostgres.PostgresContainer
}

// Start implements engine.Engine.
func (Engine) Start(ctx context.Context, image string) (engine.Server, error) {
	container, err := tcpostgres.Run(ctx, image,
		tcpostgres.WithUsername(username),
		tcpostgres.WithDatabase("postgres"),
		tcpostgres.BasicWaitStrategies(),
	)
	// Run can return a container together with an error.
	s := &server{container: container}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("start %s: %w", image, err), s.Close())
	}
	return s, nil
}

// Close implements engine.Server.
func (s *server) Close() error {
	if s.container == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return s.container.Terminate(ctx)
}

type database struct {
	server *server
	name   string
}

// CreateDatabase implements engine.Server.
func (s *server) CreateDatabase(ctx context.Context, name string) (engine.Database, error) {
	if err := s.exec(ctx, "createdb", "-U", username, name); err != nil {
		return nil, fmt.Errorf("create database: %w", err)
	}
	return &database{server: s, name: name}, nil
}

// Apply implements migration.Applier.
//
// It uses the psql in the container, because psql splits statements correctly
// and runs each on its own. CREATE INDEX CONCURRENTLY, which is common in
// migrations, fails when a driver sends a whole file at once.
func (d *database) Apply(ctx context.Context, script migration.Script) error {
	const path = "/tmp/seqhunt.sql"
	if err := d.server.container.CopyToContainer(ctx, []byte(script.SQL), path, 0o644); err != nil {
		return err
	}
	return d.server.exec(ctx, "psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-U", username, "-d", d.name, "-f", path)
}

func (s *server) exec(ctx context.Context, cmd ...string) error {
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

type planner struct {
	conn    *pgx.Conn
	indexes indexes
}

// NewPlanner connects to the database and applies settings to the session.
func (d *database) NewPlanner(ctx context.Context, settings map[string]string) (engine.Planner, error) {
	conn, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}
	p := &planner{conn: conn}
	if err := p.prepare(ctx, settings); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (d *database) connect(ctx context.Context) (*pgx.Conn, error) {
	uri, err := d.server.container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return nil, err
	}
	config, err := pgx.ParseConfig(uri)
	if err != nil {
		return nil, err
	}
	config.Database = d.name
	return pgx.ConnectConfig(ctx, config)
}

// Close closes the connection.
func (p *planner) Close() { closeConn(p.conn) }

func closeConn(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = conn.Close(ctx)
}

func (p *planner) prepare(ctx context.Context, settings map[string]string) error {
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
	p.indexes = indexes{}
	var name string
	var idx index
	_, err = pgx.ForEachRow(rows, []any{&name, &idx.BTree, &idx.Partial, &idx.LeadingColumn}, func() error {
		p.indexes[name] = append(p.indexes[name], idx)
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
func (p *planner) Scans(ctx context.Context, query string) ([]plan.Scan, error) {
	// GENERIC_PLAN accepts $1 without a value, but only in the simple protocol.
	results, err := p.conn.PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, FORMAT JSON) "+query).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(results) != 1 || len(results[0].Rows) != 1 {
		return nil, errors.New("unexpected EXPLAIN output")
	}
	var explained []struct {
		Plan node
	}
	if err := json.Unmarshal(results[0].Rows[0][0], &explained); err != nil {
		return nil, fmt.Errorf("EXPLAIN output: %w", err)
	}
	var found []plan.Scan
	for _, e := range explained {
		found = append(found, scans(e.Plan, p.indexes)...)
	}
	return found, nil
}
