package sqlite

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
)

// page is where a table or an index starts, which is how bytecode names it.
type page struct{ db, root int }

// object is a table, or an index if index is not empty.
type object struct {
	table   string
	index   string
	partial bool
}

type virtualTable struct{ name, module string }

type schema struct {
	objects map[page]object
	// virtual tables have no page. Bytecode names them by a pointer.
	virtual map[string]virtualTable
}

var virtualModule = regexp.MustCompile("(?is)^CREATE\\s+VIRTUAL\\s+TABLE\\s+(?:\"(?:[^\"]|\"\")*\"|`(?:[^`]|``)*`|\\[[^\\]]*\\]|\\S+)\\s+USING\\s+(\\w+)")

func loadSchema(ctx context.Context, conn *sql.Conn) (schema, error) {
	s := schema{objects: map[page]object{}, virtual: map[string]virtualTable{}}
	for db, name := range []string{"main", "temp"} {
		s.objects[page{db, 1}] = object{table: "sqlite_schema"}
		rows, err := query(ctx, conn, `
			SELECT s.type, s.name, s.tbl_name, s.rootpage, s.sql,
			       (SELECT i.partial FROM pragma_index_list(s.tbl_name, ?1) i WHERE i.name = s.name)
			FROM `+name+`.sqlite_schema s WHERE s.type IN ('table', 'index')`, name)
		if err != nil {
			return schema{}, err
		}
		for _, r := range rows {
			o := object{table: text(r[2])}
			if text(r[0]) == "index" {
				o.index = text(r[1])
				o.partial = number(r[5]) != 0
			}
			if root := number(r[3]); root != 0 {
				s.objects[page{db, root}] = o
				continue
			}
			pointer, err := virtualPointer(ctx, conn, name, o.table)
			if err != nil {
				return schema{}, err
			}
			v := virtualTable{name: o.table}
			if m := virtualModule.FindStringSubmatch(text(r[4])); m != nil {
				v.module = strings.ToLower(m[1])
			}
			s.virtual[pointer] = v
		}
	}
	return s, nil
}

// virtualPointer finds out how bytecode names a virtual table.
func virtualPointer(ctx context.Context, conn *sql.Conn, db, table string) (string, error) {
	ops, err := explain(ctx, conn, `SELECT 1 FROM `+db+`."`+strings.ReplaceAll(table, `"`, `""`)+`"`)
	if err != nil {
		return "", err
	}
	for _, o := range ops {
		if o.code == "VOpen" {
			return o.p4, nil
		}
	}
	return "", nil
}
