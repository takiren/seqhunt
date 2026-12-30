package seed

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func domain(size uint64) *Domain {
	return &Domain{Size: size, Format: func(n uint64) string { return fmt.Sprint(n) }}
}

func idTable(name string, rows int) *Table {
	return &Table{Name: name, Rows: rows, Columns: []Column{{Name: "id", Domain: domain(1 << 31)}}, Keys: [][]int{{0}}}
}

// check fails if a key repeats, or if a foreign key points to nothing and there
// was no warning about it.
func check(t *testing.T, warnings []string, tables ...*Table) {
	t.Helper()
	all := strings.Join(warnings, "\n")
	tuple := func(tab *Table, columns []int, row int) (string, bool) {
		s := ""
		for _, c := range columns {
			v, ok := tab.Value(c, row)
			if !ok {
				return "", false
			}
			s += v + ","
		}
		return s, true
	}
	for _, tab := range tables {
		for _, key := range tab.Keys {
			seen := map[string]bool{}
			for row := range tab.Len() {
				v, ok := tuple(tab, key, row)
				if ok && seen[v] {
					t.Fatalf("%s: key %v repeats %q in row %d", tab.Name, key, v, row)
				}
				seen[v] = true
			}
		}
		for c, column := range tab.Columns {
			for row := range tab.Len() {
				if _, ok := tab.Value(c, row); !ok && !column.Nullable && tab.Existing == nil {
					t.Fatalf("%s.%s is NULL in row %d", tab.Name, column.Name, row)
				}
			}
		}
		for _, fk := range tab.ForeignKeys {
			parents := map[string]bool{}
			for row := range fk.Parent.Len() {
				v, _ := tuple(fk.Parent, fk.ParentColumns, row)
				parents[v] = true
			}
			missing := 0
			for row := range tab.Len() {
				if v, ok := tuple(tab, fk.Columns, row); ok && !parents[v] {
					missing++
				}
			}
			warning := fmt.Sprintf("%d rows of %s point to missing rows of %s", missing, tab.Name, fk.Parent.Name)
			if missing > 0 && !strings.Contains(all, warning) {
				t.Fatalf("no warning that %s", warning)
			}
		}
	}
}

func distinct(tab *Table, column int) int {
	seen := map[string]bool{}
	for row := range tab.Len() {
		if v, ok := tab.Value(column, row); ok {
			seen[v] = true
		}
	}
	return len(seen)
}

func references(parent *Table, columns ...int) *ForeignKey {
	fk := &ForeignKey{Columns: columns, Parent: parent}
	for i := range columns {
		fk.ParentColumns = append(fk.ParentColumns, i)
	}
	return fk
}

// tenantTable has the key (tenant_id, id).
func tenantTable(name string, rows int, ids uint64, tenants *Table) *Table {
	return &Table{
		Name: name, Rows: rows, Keys: [][]int{{0, 1}}, ForeignKeys: []*ForeignKey{references(tenants, 0)},
		Columns: []Column{{Name: "tenant_id", Domain: domain(1 << 31)}, {Name: "id", Domain: domain(ids)}},
	}
}

func wantLen(t *testing.T, tab *Table, want int) {
	t.Helper()
	if got := tab.Len(); got != want {
		t.Errorf("%s has %d rows, want %d", tab.Name, got, want)
	}
}

func TestLinkTable(t *testing.T) {
	for _, tt := range []struct{ rows, want int }{{50, 50}, {600, 600}, {5000, 600}} {
		users, roles := idTable("users", 30), idTable("roles", 20)
		link := &Table{
			Name: "user_roles", Rows: tt.rows, Columns: []Column{{Name: "user_id"}, {Name: "role_id"}}, Keys: [][]int{{0, 1}},
			ForeignKeys: []*ForeignKey{
				{Columns: []int{0}, Parent: users, ParentColumns: []int{0}},
				{Columns: []int{1}, Parent: roles, ParentColumns: []int{0}},
			},
		}
		warnings := Prepare([]*Table{link, users, roles})
		if (len(warnings) > 0) != (tt.want < tt.rows) {
			t.Errorf("warnings: %q", warnings)
		}
		check(t, warnings, link, users, roles)
		wantLen(t, link, tt.want)
	}
}

// The primary key of profiles is its foreign key, and avatars points to that.
func TestOneToOneChain(t *testing.T) {
	users, profiles, avatars := idTable("users", 100), idTable("profiles", 500), idTable("avatars", 40)
	profiles.ForeignKeys = []*ForeignKey{{Columns: []int{0}, Parent: users, ParentColumns: []int{0}}}
	avatars.ForeignKeys = []*ForeignKey{{Columns: []int{0}, Parent: profiles, ParentColumns: []int{0}}}
	warnings := Prepare([]*Table{avatars, profiles, users})
	if len(warnings) != 1 { // profiles gets fewer rows
		t.Errorf("warnings: %q", warnings)
	}
	check(t, warnings, users, profiles, avatars)
	wantLen(t, profiles, 100)
	wantLen(t, avatars, 40)
}

func TestCircles(t *testing.T) {
	for _, nullable := range []bool{true, false} {
		a, b := idTable("a", 200), idTable("b", 300)
		a.Columns = append(a.Columns, Column{Name: "b_id", Nullable: nullable}, Column{Name: "parent_id", Nullable: nullable})
		b.Columns = append(b.Columns, Column{Name: "a_id", Nullable: nullable})
		a.ForeignKeys = []*ForeignKey{
			{Columns: []int{1}, Parent: b, ParentColumns: []int{0}},
			{Columns: []int{2}, Parent: a, ParentColumns: []int{0}},
		}
		b.ForeignKeys = []*ForeignKey{{Columns: []int{1}, Parent: a, ParentColumns: []int{0}}}
		warnings := Prepare([]*Table{a, b})
		if len(warnings) > 0 {
			t.Errorf("warnings: %q", warnings)
		}
		check(t, warnings, a, b)
		if _, ok := a.Value(2, 0); ok == nullable {
			t.Errorf("nullable %t: the first row has a parent: %t", nullable, ok)
		}
	}
}

// The columns of a primary key refer to each other and never end at a value.
func TestCircleWithoutValues(t *testing.T) {
	a, b := idTable("a", 10), idTable("b", 10)
	a.ForeignKeys = []*ForeignKey{{Columns: []int{0}, Parent: b, ParentColumns: []int{0}}}
	b.ForeignKeys = []*ForeignKey{{Columns: []int{0}, Parent: a, ParentColumns: []int{0}}}
	check(t, Prepare([]*Table{a, b}), a, b)
	wantLen(t, a, 10)
	wantLen(t, b, 10)
}

// Comments refer to a parent of the same tenant.
func TestTenantTree(t *testing.T) {
	tenants := idTable("tenants", 10)
	comments := &Table{
		Name: "comments", Rows: 2000, Keys: [][]int{{0, 1}},
		Columns: []Column{{Name: "tenant_id"}, {Name: "id", Domain: domain(1 << 31)}, {Name: "parent_id", Nullable: true}},
	}
	comments.ForeignKeys = []*ForeignKey{
		{Columns: []int{0}, Parent: tenants, ParentColumns: []int{0}},
		{Columns: []int{0, 2}, Parent: comments, ParentColumns: []int{0, 1}},
	}
	warnings := Prepare([]*Table{comments, tenants})
	if len(warnings) > 0 {
		t.Errorf("warnings: %q", warnings)
	}
	check(t, warnings, comments, tenants)
	wantLen(t, comments, 2000)
}

// Both keys need the same small columns, so some rows have to go. Children
// must not point to those.
func TestOverlappingKeys(t *testing.T) {
	small := &Table{
		Name: "small", Rows: 100, Keys: [][]int{{0, 1}, {1, 2}},
		Columns: []Column{{Name: "a", Domain: domain(12)}, {Name: "b", Domain: domain(12)}, {Name: "c", Domain: domain(12)}},
	}
	child := &Table{
		Name: "child", Rows: 500, Columns: []Column{{Name: "a"}, {Name: "b"}},
		ForeignKeys: []*ForeignKey{{Columns: []int{0, 1}, Parent: small, ParentColumns: []int{0, 1}}},
	}
	warnings := Prepare([]*Table{child, small})
	if len(warnings) > 0 {
		t.Errorf("warnings: %q", warnings)
	}
	check(t, warnings, small, child)
	if small.Len() < 50 {
		t.Errorf("only %d of 100 rows are left", small.Len())
	}
}

func TestExistingParent(t *testing.T) {
	one, two := "admin", "guest"
	roles := &Table{Name: "roles", Columns: []Column{{Name: "code"}}, Keys: [][]int{{0}}, Existing: [][]*string{{&one}, {&two}}}
	users := idTable("users", 100)
	users.Columns = append(users.Columns, Column{Name: "role"})
	users.ForeignKeys = []*ForeignKey{{Columns: []int{1}, Parent: roles, ParentColumns: []int{0}}}
	warnings := Prepare([]*Table{users, roles})
	if len(warnings) > 0 {
		t.Errorf("warnings: %q", warnings)
	}
	check(t, warnings, users, roles)
}

// Both columns of a link table need many values, or plans that filter by the
// second one are wrong.
func TestLinkTableHasManyValues(t *testing.T) {
	for _, rows := range []int{1000, 20000} {
		users, groups := idTable("users", rows), idTable("groups", rows)
		link := &Table{
			Name: "link", Rows: rows, Columns: []Column{{Name: "user_id"}, {Name: "group_id"}}, Keys: [][]int{{0, 1}},
			ForeignKeys: []*ForeignKey{references(users, 0), references(groups, 1)},
		}
		check(t, Prepare([]*Table{link, users, groups}), link, users, groups)
		for c := range link.Columns {
			if n := distinct(link, c); n < rows/2 {
				t.Errorf("%d rows: %s has only %d values", rows, link.Columns[c].Name, n)
			}
		}
	}
}

func TestEmptyParent(t *testing.T) {
	for _, nullable := range []bool{true, false} {
		parent, child := idTable("parent", 0), idTable("child", 100)
		child.Columns = append(child.Columns, Column{Name: "parent_id", Nullable: nullable, Domain: domain(1 << 31)})
		child.ForeignKeys = []*ForeignKey{references(parent, 1)}
		warnings := Prepare([]*Table{child, parent})
		check(t, warnings, child, parent)
		if (len(warnings) == 0) != nullable {
			t.Errorf("nullable %t: warnings: %q", nullable, warnings)
		}
	}
}

func TestExistingParentWithNull(t *testing.T) {
	code := "a"
	parent := &Table{Name: "parent", Columns: []Column{{Name: "code", Nullable: true}}, Keys: [][]int{{0}}, Existing: [][]*string{{nil}, {&code}}}
	child := idTable("child", 100)
	child.Columns = append(child.Columns, Column{Name: "code", Domain: domain(1 << 31)})
	child.ForeignKeys = []*ForeignKey{references(parent, 1)}
	check(t, Prepare([]*Table{child, parent}), child, parent)
	if n := distinct(child, 1); n != 1 {
		t.Errorf("got %d codes, want 1", n)
	}
}

// Users and projects of a member have to belong to the same tenant.
func TestSharedTenant(t *testing.T) {
	tenants := idTable("tenants", 10)
	users, projects := tenantTable("users", 100, 1<<31, tenants), tenantTable("projects", 100, 20, tenants)
	members := &Table{
		Name: "members", Rows: 500, Keys: [][]int{{0, 1, 2}},
		Columns:     []Column{{Name: "tenant_id"}, {Name: "user_id"}, {Name: "no"}},
		ForeignKeys: []*ForeignKey{references(tenants, 0), references(users, 0, 1), references(projects, 0, 2)},
	}
	warnings := Prepare([]*Table{members, users, projects, tenants})
	if len(warnings) > 0 {
		t.Errorf("warnings: %q", warnings)
	}
	check(t, warnings, members, users, projects, tenants)
	wantLen(t, members, 500)
}

// A team has a lead and a person has a team, all within one tenant.
func TestSharedTenantCircle(t *testing.T) {
	for _, nullable := range []bool{true, false} {
		tenants := idTable("tenants", 5)
		teams, people := tenantTable("teams", 300, 1<<31, tenants), tenantTable("people", 1000, 1<<31, tenants)
		teams.Columns = append(teams.Columns, Column{Name: "lead_id", Nullable: nullable, Domain: domain(1 << 31)})
		people.Columns = append(people.Columns, Column{Name: "team_id", Nullable: nullable, Domain: domain(1 << 31)})
		teams.ForeignKeys = append(teams.ForeignKeys, references(people, 0, 2))
		people.ForeignKeys = append(people.ForeignKeys, references(teams, 0, 2))
		warnings := Prepare([]*Table{people, teams, tenants})
		if len(warnings) > 0 {
			t.Errorf("nullable %t: warnings: %q", nullable, warnings)
		}
		check(t, warnings, tenants, teams, people)
	}
}

// A category has a unique name among its siblings, and most have a parent.
func TestUniqueWithinParent(t *testing.T) {
	categories := idTable("categories", 1000)
	categories.Columns = append(categories.Columns, Column{Name: "parent_id", Nullable: true}, Column{Name: "name", Domain: domain(1 << 31)})
	categories.Keys = append(categories.Keys, []int{1, 2})
	categories.ForeignKeys = []*ForeignKey{references(categories, 1)}
	check(t, Prepare([]*Table{categories}), categories)
	roots := 0
	for row := range categories.Len() {
		if _, ok := categories.Value(1, row); !ok {
			roots++
		}
	}
	if roots < 50 || roots > 150 {
		t.Errorf("%d of 1000 categories have no parent", roots)
	}
}

// A soft key must not cost rows.
func TestSoftKey(t *testing.T) {
	prices := idTable("prices", 100)
	prices.Columns = append(prices.Columns, Column{Name: "current", Domain: domain(2)}, Column{Name: "code", Domain: domain(1000)})
	prices.SoftKeys = [][]int{{1}, {1, 2}}
	check(t, Prepare([]*Table{prices}), prices)
	wantLen(t, prices, 100)
	if n := distinct(prices, 2); n != 100 {
		t.Errorf("got %d codes, want 100", n)
	}
}

// Whatever the schema, keys hold and every broken foreign key has a warning.
func TestRandomSchemas(t *testing.T) {
	for seed := range uint64(5000) {
		r := rand.New(rand.NewPCG(seed, 0))
		tables := make([]*Table, 1+r.IntN(4))
		for i := range tables {
			tab := &Table{Name: fmt.Sprint("t", i), Rows: r.IntN(120)}
			for c := range 2 + r.IntN(4) {
				size := []uint64{1, 3, 20, 500, 1 << 31}[r.IntN(5)]
				d := domain(size)
				d.Spread = r.IntN(2) == 0
				tab.Columns = append(tab.Columns, Column{Name: fmt.Sprint("c", c), Nullable: r.IntN(3) == 0, Domain: d})
			}
			for range 1 + r.IntN(3) {
				tab.Keys = append(tab.Keys, r.Perm(len(tab.Columns))[:1+r.IntN(2)])
			}
			tables[i] = tab
		}
		for _, tab := range tables {
			for range r.IntN(4) {
				parent := tables[r.IntN(len(tables))]
				key := parent.Keys[r.IntN(len(parent.Keys))]
				tab.ForeignKeys = append(tab.ForeignKeys, &ForeignKey{
					Columns: r.Perm(len(tab.Columns))[:len(key)], Parent: parent, ParentColumns: key,
				})
			}
		}
		warnings := Prepare(tables)
		if !t.Run(fmt.Sprint(seed), func(t *testing.T) { check(t, warnings, tables...) }) {
			return
		}
	}
}
