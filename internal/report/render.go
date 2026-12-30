package report

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Renderer writes a report in one format.
type Renderer interface {
	Render(w io.Writer, r *Report) error
}

// RendererFunc lets a function be a Renderer.
type RendererFunc func(w io.Writer, r *Report) error

func (f RendererFunc) Render(w io.Writer, r *Report) error { return f(w, r) }

// To support a new format, add it here.
var renderers = map[string]Renderer{
	"json":     RendererFunc(renderJSON),
	"yaml":     RendererFunc(renderYAML),
	"markdown": RendererFunc(renderMarkdown),
}

// Formats lists the values accepted by NewRenderer.
func Formats() []string {
	return slices.Sorted(maps.Keys(renderers))
}

// NewRenderer returns the renderer for a format.
func NewRenderer(format string) (Renderer, error) {
	if r, ok := renderers[format]; ok {
		return r, nil
	}
	return nil, fmt.Errorf("unknown report format %q: want one of %s", format, strings.Join(Formats(), ", "))
}

func renderJSON(w io.Writer, r *Report) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false) // keep "<" in SQL readable
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func renderYAML(w io.Writer, r *Report) error {
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(r); err != nil {
		return err
	}
	return enc.Close()
}

func renderMarkdown(w io.Writer, r *Report) error {
	var b strings.Builder

	b.WriteString("# seqhunt report\n\n")
	for _, e := range r.Engines {
		fmt.Fprintf(&b, "- Engine: %s\n", e.Name)
		if e.Image != "" {
			fmt.Fprintf(&b, "  - Image: `%s`\n", e.Image)
		}
		for _, name := range slices.Sorted(maps.Keys(e.Settings)) {
			fmt.Fprintf(&b, "  - Setting: `%s=%s`\n", name, e.Settings[name])
		}
		if e.SeedRows > 0 {
			fmt.Fprintf(&b, "  - Seed: %d rows per table\n", e.SeedRows)
		}
		for _, name := range slices.Sorted(maps.Keys(e.SeedTables)) {
			fmt.Fprintf(&b, "  - Seed: `%s=%d`\n", name, e.SeedTables[name])
		}
	}

	b.WriteString("\n## Summary\n\n| Status | Queries |\n| --- | ---: |\n")
	for _, row := range []struct {
		status Status
		count  int
	}{
		{StatusSeqScan, r.Summary.SeqScan},
		{StatusFullIndexScan, r.Summary.FullIndexScan},
		{StatusIndexScan, r.Summary.IndexScan},
		{StatusNoScan, r.Summary.NoScan},
		{StatusError, r.Summary.Error},
	} {
		fmt.Fprintf(&b, "| %s | %d |\n", row.status, row.count)
	}
	fmt.Fprintf(&b, "| **total** | %d |\n", r.Summary.Total)

	b.WriteString("\n## Queries\n\n| Query | Engine | File | Status |\n| --- | --- | --- | --- |\n")
	for _, q := range r.Queries {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", cell(q.Name), q.Engine, cell(q.File), q.Status)
	}

	for _, q := range r.Queries {
		fmt.Fprintf(&b, "\n### %s\n\n```sql\n%s\n```\n", q.Name, q.SQL)
		if q.Error != "" {
			fmt.Fprintf(&b, "\nError: %s\n", q.Error)
		}
		if len(q.Scans) == 0 {
			continue
		}
		b.WriteString("\n| Table | Scan | Index | Condition | Filter |\n| --- | --- | --- | --- | --- |\n")
		for _, s := range q.Scans {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
				cell(s.Table), s.Type, cell(strings.Join(s.Indexes, ", ")), code(s.Condition), code(s.Filter))
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func cell(s string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(s)
}

func code(s string) string {
	if s == "" {
		return ""
	}
	return "`" + cell(s) + "`"
}
