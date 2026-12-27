package sqlc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Query is a query as sqlc understood it: macros such as sqlc.arg and "*" are
// already expanded into plain SQL.
type Query struct {
	Name     string `json:"name"`
	Command  string `json:"cmd"`
	Filename string `json:"filename"`
	Text     string `json:"text"`
}

// Queries runs sqlc on p with its built-in JSON generator. The user's config
// and generated code are left alone.
func (c *Config) Queries(ctx context.Context, sqlcPath string, p Package) ([]Query, error) {
	tmp, err := os.MkdirTemp("", "seqhunt-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	// sqlc resolves paths against the config file, even absolute ones.
	rel := func(paths Paths) ([]string, error) {
		out := make([]string, len(paths))
		for i, path := range paths {
			var err error
			if out[i], err = filepath.Rel(tmp, filepath.Join(c.dir, path)); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	queries, err := rel(p.Queries)
	if err != nil {
		return nil, err
	}
	schema, err := rel(p.Schema)
	if err != nil {
		return nil, err
	}

	const outFile = "request.json"
	config, err := json.Marshal(map[string]any{
		"version": "2",
		"sql": []any{map[string]any{
			"engine":  p.Engine,
			"queries": queries,
			"schema":  schema,
			"gen":     map[string]any{"json": map[string]any{"out": "out", "filename": outFile}},
		}},
	})
	if err != nil {
		return nil, err
	}
	configPath := filepath.Join(tmp, "sqlc.json")
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, sqlcPath, "generate", "-f", configPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sqlc generate: %w\n%s", err, strings.TrimSpace(string(out)))
	}

	data, err := os.ReadFile(filepath.Join(tmp, "out", outFile))
	if err != nil {
		return nil, err
	}
	var request struct {
		Queries []Query `json:"queries"`
	}
	if err := json.Unmarshal(data, &request); err != nil {
		return nil, fmt.Errorf("sqlc output: %w", err)
	}
	return request.Queries, nil
}
