// Package migration turns schema files into the SQL that migrates a database up.
package migration

import (
	"fmt"
	"regexp"
	"strings"
)

// Auto picks a format for each file by looking at its name and markers.
const Auto = "auto"

// Format knows the file conventions of one migration tool.
type Format interface {
	Name() string
	// Detect reports whether a file is written for this tool.
	Detect(filename, content string) bool
	// Up returns the SQL to apply. It returns false if the whole file is a rollback.
	Up(filename, content string) (string, bool)
}

// The order matters to Auto: plain accepts every file, so it comes last.
var formats = []Format{
	markers{
		name: "goose",
		up:   regexp.MustCompile(`(?i)^\s*--\s*\+goose\s+up\b`),
		down: regexp.MustCompile(`(?i)^\s*--\s*\+goose\s+down\b`),
	},
	markers{
		name: "sql-migrate",
		up:   regexp.MustCompile(`(?i)^\s*--\s*\+migrate\s+up\b`),
		down: regexp.MustCompile(`(?i)^\s*--\s*\+migrate\s+down\b`),
	},
	markers{
		name: "dbmate",
		up:   regexp.MustCompile(`(?i)^\s*--\s*migrate:up\b`),
		down: regexp.MustCompile(`(?i)^\s*--\s*migrate:down\b`),
	},
	golangMigrate{},
	plain{},
}

// Names lists the values accepted by New.
func Names() []string {
	names := []string{Auto}
	for _, f := range formats {
		names = append(names, f.Name())
	}
	return names
}

// New returns the format with the given name.
func New(name string) (Format, error) {
	if name == Auto {
		return auto{}, nil
	}
	for _, f := range formats {
		if f.Name() == name {
			return f, nil
		}
	}
	return nil, fmt.Errorf("unknown migration format %q: want one of %s", name, strings.Join(Names(), ", "))
}

type auto struct{}

func (auto) Name() string               { return Auto }
func (auto) Detect(string, string) bool { return true }

func (auto) Up(filename, content string) (string, bool) {
	for _, f := range formats {
		if f.Detect(filename, content) {
			return f.Up(filename, content)
		}
	}
	return content, true
}

// markers handles tools that keep up and down in one file, split by comments.
type markers struct {
	name     string
	up, down *regexp.Regexp
}

func (m markers) Name() string { return m.name }

func (m markers) Detect(_, content string) bool {
	for line := range strings.Lines(content) {
		if m.up.MatchString(line) || m.down.MatchString(line) {
			return true
		}
	}
	return false
}

func (m markers) Up(_, content string) (string, bool) {
	var b strings.Builder
	inUp, found := false, false
	for line := range strings.Lines(content) {
		switch {
		case m.up.MatchString(line):
			inUp, found = true, true
		case m.down.MatchString(line):
			inUp = false
		}
		if inUp {
			b.WriteString(line)
		} else {
			// Keep line numbers, so that psql errors point at the original file.
			b.WriteByte('\n')
		}
	}
	return b.String(), found
}

type golangMigrate struct{}

func (golangMigrate) Name() string { return "golang-migrate" }

func (golangMigrate) Detect(filename, _ string) bool {
	return strings.HasSuffix(filename, ".up.sql") || strings.HasSuffix(filename, ".down.sql")
}

func (golangMigrate) Up(filename, content string) (string, bool) {
	return content, !strings.HasSuffix(filename, ".down.sql")
}

type plain struct{}

func (plain) Name() string                               { return "plain" }
func (plain) Detect(string, string) bool                 { return true }
func (plain) Up(_ string, content string) (string, bool) { return content, true }
