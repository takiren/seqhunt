package mysql

import (
	"strings"
	"testing"
)

func TestFill(t *testing.T) {
	const (
		num  = typeLongLong
		str  = fieldType(253)
		date = typeDate
	)
	tests := []struct {
		name  string
		query string
		types []fieldType
		want  string
	}{
		{"types", "a = ? AND b = ? AND c = ?", []fieldType{num, str, date}, "a = 1 AND b = '1' AND c = '2020-01-01'"},
		{"not a placeholder", "'?' \"?\" `?` 'it''s ?' 'a\\'?' -- ?\n # ?\n /* ? */ ?", []fieldType{num}, "'?' \"?\" `?` 'it''s ?' 'a\\'?' -- ?\n # ?\n /* ? */ 1"},
		{"minus is no comment", "a--? = b", []fieldType{num}, "a-- 1 = b"},
		{"slice", "id IN (/*SLICE:ids*/?)", []fieldType{num}, "id IN (/*SLICE:ids*/ 1 )"},
		{"range", "a > ? AND a <= ?", []fieldType{num, num}, "a > 1 AND a <= 100"},
		{"reversed range", "? < a AND ? >= a", []fieldType{num, num}, "1 < a AND 100 >= a"},
		{"between", "a BETWEEN ? AND ? AND b = ?", []fieldType{num, num, num}, "a BETWEEN 1 AND 100 AND b = 1"},
		{"limit", "ORDER BY a LIMIT ? OFFSET ?", []fieldType{num, num}, "ORDER BY a LIMIT 1 OFFSET 1"},
		{"optional", "(? IS NULL OR a = ?)", []fieldType{num, num}, "( OPAQUE IS NULL OR a = 1 )"},
		{"compared with a literal", "(? = 0 OR '' <> ? OR a = ?)", []fieldType{num, str, num}, "( OPAQUE = 0 OR '' <> OPAQUE OR a = 1 )"},
		{"truth value", "(? OR a = ?) AND NOT ?", []fieldType{num, num, num}, "( OPAQUE OR a = 1 ) AND NOT OPAQUE"},
		{"arithmetic", "a + 1 = ?", []fieldType{num}, "a + 1 = 1"},
		{"order by", "ORDER BY ?", []fieldType{num}, "ORDER BY OPAQUE"},
		{"JSON operator", "a->'$.b' = ?", []fieldType{typeJSON}, "a->'$.b' = 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := fill(tt.query, tt.types, candidates[0])
			if err != nil {
				t.Fatal(err)
			}
			// The number of spaces does not matter.
			got = strings.Join(strings.Fields(got), " ")
			want := strings.Join(strings.Fields(strings.ReplaceAll(tt.want, "OPAQUE", opaque)), " ")
			if got != want {
				t.Errorf("\n got %s\nwant %s", got, want)
			}
		})
	}

	if _, err := fill("a = ?", nil, candidates[0]); err == nil {
		t.Error("no error although MySQL found no parameter")
	}
}

func TestComparedSubqueries(t *testing.T) {
	const query = "SELECT (SELECT 1) FROM (SELECT 2) d WHERE a = (SELECT max(b) FROM t) AND c IN (SELECT 4) AND (SELECT 5) > 0"
	var got []string
	for _, s := range comparedSubqueries(query) {
		got = append(got, query[s.start:s.end])
	}
	if want := "SELECT max(b) FROM t|SELECT 5"; strings.Join(got, "|") != want {
		t.Errorf("got %q, want %s", got, want)
	}
}

func TestRepeatDerivedTables(t *testing.T) {
	got := repeatDerivedTables("SELECT * FROM t JOIN (SELECT max(id) id FROM t) m USING (id) WHERE a IN (SELECT 1)")
	const want = "SELECT * FROM t JOIN ((SELECT max(id) id FROM t\n) UNION ALL (SELECT max(id) id FROM t\n)) m USING (id) WHERE a IN (SELECT 1)"
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

func TestDropEmptyStatements(t *testing.T) {
	for script, want := range map[string]string{
		"-- only a comment\n":                      "",
		"-- a\n;; CREATE TABLE t (a INT); -- b":    "CREATE TABLE t (a INT);",
		"SELECT ';;' /* c */;\n;\nSELECT 2":        "SELECT ';;'  ;  \nSELECT 2",
		"/*!40101 SET NAMES utf8mb4 */;SELECT '#'": "/*!40101 SET NAMES utf8mb4 */;SELECT '#'",
	} {
		if got := dropEmptyStatements(script); strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(want), " ") {
			t.Errorf("%q:\n got %q\nwant %q", script, got, want)
		}
	}
}
