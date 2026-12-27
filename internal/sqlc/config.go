// Package sqlc reads sqlc configs and asks sqlc for the queries it parsed.
package sqlc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Config is the part of a version 2 sqlc config that seqhunt needs.
type Config struct {
	Version string    `yaml:"version"`
	SQL     []Package `yaml:"sql"`

	dir string
}

// Package is one entry of the "sql" list.
type Package struct {
	Engine  string `yaml:"engine"`
	Queries Paths  `yaml:"queries"`
	Schema  Paths  `yaml:"schema"`
}

// Paths is a path or a list of paths.
type Paths []string

func (p *Paths) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*p = Paths{node.Value}
		return nil
	}
	return node.Decode((*[]string)(p))
}

// LoadConfig reads a config. An empty path means the default file names in the
// current directory.
func LoadConfig(path string) (*Config, error) {
	if path == "" {
		var err error
		if path, err = findConfig(); err != nil {
			return nil, err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// JSON is valid YAML, so one parser reads every config.
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Version != "2" {
		return nil, fmt.Errorf("%s: unsupported sqlc config version %q: only version 2 is supported", path, c.Version)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	c.dir = filepath.Dir(abs)
	return &c, nil
}

func findConfig() (string, error) {
	for _, name := range []string{"sqlc.yaml", "sqlc.yml", "sqlc.json"} {
		_, err := os.Stat(name)
		if err == nil {
			return name, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", errors.New("no sqlc.yaml, sqlc.yml or sqlc.json in the current directory: use --input")
}

// SchemaFiles returns the schema files of p in the order sqlc reads them:
// paths as listed, and files in a directory by name.
func (c *Config) SchemaFiles(p Package) ([]string, error) {
	var files []string
	for _, pattern := range p.Schema {
		matches, err := filepath.Glob(filepath.Join(c.dir, pattern))
		if err != nil {
			return nil, fmt.Errorf("schema %q: %w", pattern, err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("schema %q: no such file", pattern)
		}
		sort.Strings(matches)
		for _, match := range matches {
			info, err := os.Stat(match)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				files = append(files, match)
				continue
			}
			entries, err := os.ReadDir(match)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && !strings.HasPrefix(e.Name(), ".") {
					files = append(files, filepath.Join(match, e.Name()))
				}
			}
		}
	}
	if len(files) == 0 {
		return nil, errors.New("no schema files found")
	}
	return files, nil
}
