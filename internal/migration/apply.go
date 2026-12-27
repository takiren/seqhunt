package migration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// Script is the SQL of one schema file, without its rollback.
type Script struct {
	Name string
	SQL  string
}

// Applier runs scripts on a database. Each database engine implements it.
type Applier interface {
	// Apply runs one script, which may hold many statements.
	Apply(ctx context.Context, script Script) error
}

// Load reads schema files and keeps what migrates the database up.
func Load(files []string, format Format) ([]Script, error) {
	var scripts []Script
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		if up, ok := format.Up(filepath.Base(file), string(content)); ok {
			scripts = append(scripts, Script{Name: file, SQL: up})
		}
	}
	return scripts, nil
}

// Run applies scripts in order and stops at the first error.
func Run(ctx context.Context, db Applier, scripts []Script) error {
	for _, script := range scripts {
		if err := db.Apply(ctx, script); err != nil {
			return fmt.Errorf("apply %s: %w", script.Name, err)
		}
	}
	return nil
}
