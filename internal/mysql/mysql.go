// Package mysql runs a throwaway MySQL and asks it for query plans.
package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tclog "github.com/testcontainers/testcontainers-go/log"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/takiren/seqhunt/internal/engine"
	"github.com/takiren/seqhunt/internal/migration"
)

const username = "root"

// Testcontainers logs its progress to stderr by default. Errors are returned
// anyway, so keep the output of the CLI clean.
func init() { tclog.SetDefault(tclog.NewNoopLogger()) }

// Engine is the MySQL engine.
type Engine struct{}

var _ engine.Engine = Engine{}

func (Engine) Name() string { return "mysql" }

// DefaultImage is the newest LTS release.
func (Engine) DefaultImage() string { return "mysql:9.7" }

// DefaultSettings is empty. MySQL has no setting like enable_seqscan, so
// prepareSchema makes the tables look large instead.
func (Engine) DefaultSettings() map[string]string { return nil }

type server struct {
	container *tcmysql.MySQLContainer
	addr      string
}

// Start implements engine.Engine.
func (Engine) Start(ctx context.Context, image string) (engine.Server, error) {
	container, err := tcmysql.Run(ctx, image,
		tcmysql.WithUsername(username),
		// No password, so none can leak into an error.
		tcmysql.WithPassword(""),
		testcontainers.WithCmd("mysqld",
			// Without this, CREATE FUNCTION wants DETERMINISTIC or the like.
			"--skip-log-bin",
			// These only make a throwaway server start faster.
			"--performance-schema=OFF", "--mysqlx=OFF",
			"--innodb-flush-log-at-trx-commit=0", "--innodb-doublewrite=OFF",
		),
		// The image first starts a temporary server that says "port: 0".
		testcontainers.WithWaitStrategyAndDeadline(3*time.Minute, wait.ForLog("port: 3306 ")),
	)
	// Run can return a container together with an error.
	s := &server{container: container}
	if err == nil {
		err = s.connect(ctx)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("start %s: %w", image, err), s.Close())
	}
	return s, nil
}

// connect finds the address of the server and checks its version.
func (s *server) connect(ctx context.Context) error {
	var err error
	if s.addr, err = s.container.PortEndpoint(ctx, "3306/tcp", ""); err != nil {
		return err
	}
	db, err := s.open(s.config(""))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var version string
	if err := db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		return err
	}
	return checkVersion(version)
}

// checkVersion rejects servers without invisible columns, which
// prepareSchema needs.
func checkVersion(version string) error {
	if strings.Contains(version, "MariaDB") {
		return fmt.Errorf("MariaDB (%s) is not supported", version)
	}
	var major, minor, patch int
	if _, err := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch); err != nil {
		return fmt.Errorf("unknown MySQL version %q", version)
	}
	if major < 8 || major == 8 && minor == 0 && patch < 23 {
		return fmt.Errorf("MySQL %s is too old: version 8.0.23 or later is required", version)
	}
	return nil
}

func (s *server) config(database string) *mysql.Config {
	config := mysql.NewConfig()
	config.User = username
	config.Net = "tcp"
	config.Addr = s.addr
	config.DBName = database
	config.Logger = &mysql.NopLogger{} // errors are returned as well
	return config
}

func (s *server) open(config *mysql.Config) (*sql.DB, error) {
	connector, err := mysql.NewConnector(config)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(connector), nil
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
	db, err := s.open(s.config(""))
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, "CREATE DATABASE "+quote(name)); err != nil {
		return nil, fmt.Errorf("create database: %w", err)
	}
	return &database{server: s, name: name}, nil
}

var (
	delimiter = regexp.MustCompile(`(?im)^[ \t]*delimiter[ \t]+\S`)
	routine   = regexp.MustCompile(`(?i)\bcreate\s[^;]*\b(trigger|procedure|function|event)\b`)
)

// Apply implements migration.Applier.
//
// It uses the mysql client in the container, which knows DELIMITER. But most
// migration tools let the server split the statements, so their triggers and
// procedures contain ";" without a DELIMITER, and only the server can tell
// where those end.
func (d *database) Apply(ctx context.Context, script migration.Script) error {
	if routine.MatchString(script.SQL) && !delimiter.MatchString(script.SQL) {
		return d.applyOnServer(ctx, script.SQL)
	}
	const path = "/tmp/seqhunt.sql"
	if err := d.server.container.CopyToContainer(ctx, []byte(script.SQL), path, 0o644); err != nil {
		return err
	}
	return d.server.exec(ctx, "sh", "-c", `exec mysql --default-character-set=utf8mb4 -u "$1" "$2" < "$3"`,
		"mysql", username, d.name, path)
}

func (d *database) applyOnServer(ctx context.Context, script string) error {
	script = dropEmptyStatements(script)
	if script == "" {
		return nil
	}
	config := d.server.config(d.name)
	config.MultiStatements = true
	db, err := d.server.open(config)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(ctx, script)
	return err
}

func (s *server) exec(ctx context.Context, cmd ...string) error {
	code, reader, err := s.container.Exec(ctx, cmd, tcexec.Multiplexed())
	if err != nil {
		return err
	}
	out, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("mysql exited with %d: %s", code, strings.TrimSpace(string(out)))
	}
	return nil
}

// NewPlanner makes the schema fit for planning and connects to the database.
func (d *database) NewPlanner(ctx context.Context, settings map[string]string) (engine.Planner, error) {
	p := &planner{database: d.name}
	config := d.server.config(d.name)
	config.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		p.recorder = &recorder{Conn: conn}
		return p.recorder, nil
	}
	var err error
	if p.db, err = d.server.open(config); err != nil {
		return nil, err
	}
	// Settings belong to a session, so stay on one connection.
	if p.conn, err = p.db.Conn(ctx); err == nil {
		err = p.prepare(ctx, settings)
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// quote makes name an identifier.
func quote(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}
