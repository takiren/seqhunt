package mysql

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/takiren/seqhunt/internal/migration"
)

func TestCheckVersion(t *testing.T) {
	for version, ok := range map[string]bool{
		"8.0.23": true, "8.0.46": true, "8.4.13-13": true, "9.7.4": true, "26.10.0": true,
		"5.7.44": false, "8.0.22": false, "11.4.2-MariaDB-ubu2404": false, "new": false,
	} {
		if err := checkVersion(version); (err == nil) != ok {
			t.Errorf("%s: %v", version, err)
		}
	}
}

func TestUniqueKeys(t *testing.T) {
	const ddl = "CREATE TABLE `t` (\n" +
		"  `id` int NOT NULL COMMENT 'PRIMARY KEY (x)',\n" +
		"  PRIMARY KEY (`id`,`a)b` DESC),\n" +
		"  UNIQUE KEY `u ``1` ((lower(`name`)),`c`(10)) USING BTREE COMMENT ')',\n" +
		"  KEY `k` (`c`)\n" +
		") ENGINE=InnoDB"
	want := []uniqueKey{
		{padded: "DROP PRIMARY KEY, ADD PRIMARY KEY (`id`,`a)b` DESC," + padding + ")"},
		{
			padded:    "DROP INDEX `u ``1`, ADD UNIQUE KEY `u ``1` ((lower(`name`)),`c`(10)," + padding + ") USING BTREE COMMENT ')'",
			notUnique: "DROP INDEX `u ``1`, ADD KEY `u ``1` ((lower(`name`)),`c`(10)) USING BTREE COMMENT ')'",
		},
	}
	if got := uniqueKeys(ddl); !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %+v\nwant %+v", got, want)
	}
}

func TestParameterTypes(t *testing.T) {
	packet := func(payload ...byte) []byte { return append([]byte{byte(len(payload)), 0, 0, 1}, payload...) }
	header := packet(0, 1, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0)
	param := func(t fieldType) []byte {
		return packet(3, 'd', 'e', 'f', 0, 0, 0, 1, '?', 0, 12, 63, 0, 21, 0, 0, 0, byte(t), 0x80, 0, 0, 0, 0)
	}
	answer := append(append(header, param(typeLongLong)...), param(typeDate)...)
	got, err := parameterTypes(answer)
	if err != nil || !reflect.DeepEqual(got, []fieldType{typeLongLong, typeDate}) {
		t.Errorf("got %v, %v", got, err)
	}
	for n := range answer { // must not panic
		if _, err := parameterTypes(answer[:n]); err == nil {
			t.Errorf("no error after %d bytes", n)
		}
	}
}

func TestPlanningModes(t *testing.T) {
	got := planningModes("PIPES_AS_CONCAT,ANSI_QUOTES,ONLY_FULL_GROUP_BY,ANSI,STRICT_TRANS_TABLES")
	if want := "PIPES_AS_CONCAT,STRICT_TRANS_TABLES"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// TestMySQLServer covers what sqlc configs cannot reach. It needs Docker.
func TestMySQLServer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, err := Engine{}.Start(ctx, Engine{}.DefaultImage())
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = started.Close()
		}
	}()
	created, err := started.CreateDatabase(ctx, "seqhunt_0")
	if err != nil {
		t.Fatal(err)
	}
	db := created.(*database)

	for name, script := range map[string]string{
		"client": "CREATE TABLE a (n VARCHAR(9));\nDELIMITER //\nCREATE TRIGGER a_trg BEFORE INSERT ON a FOR EACH ROW\nBEGIN SET NEW.n = '日本'; SET NEW.n = 'x'; END//\nDELIMITER ;\n",
		"server": "-- a comment;\nCREATE TABLE b (n VARCHAR(9));;\nCREATE TRIGGER b_trg BEFORE INSERT ON b FOR EACH ROW\nBEGIN SET NEW.n = '日本'; SET NEW.n = 'x'; END;\n-- the end\n",
		"empty":  "-- nothing\n",
	} {
		if err := db.Apply(ctx, migration.Script{SQL: script}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Every statement counts, not only the first one.
	for name, script := range map[string]string{
		"client": "SELECT 1;\nCREATE TABEL c (n INT);",
		"server": "SELECT 1;\nCREATE FUNCTION f() RETURNS INT RETURN 1;\nCREATE TABEL c (n INT);",
	} {
		if err := db.Apply(ctx, migration.Script{SQL: script}); err == nil || !strings.Contains(err.Error(), "TABEL") {
			t.Errorf("%s: got error %v, want a syntax error", name, err)
		}
	}

	if _, err := db.NewPlanner(ctx, map[string]string{"sql_mode = '', max_seeks_for_key": "1"}); err == nil {
		t.Error("no error for a bad setting name")
	}
	planned, err := db.NewPlanner(ctx, map[string]string{"max_seeks_for_key": "100", "optimizer_switch": "mrr=off"})
	if err != nil {
		t.Fatal(err)
	}
	p := planned.(*planner)
	rows, err := queryStrings(ctx, p.conn, "SELECT ACTION_STATEMENT LIKE '%日本%' FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = 'seqhunt_0'")
	if err != nil || !reflect.DeepEqual(rows, [][]string{{"1"}, {"1"}}) {
		t.Errorf("triggers: got %v, %v", rows, err)
	}
	p.Close()

	cancel()
	closed = true
	if err := started.Close(); err != nil {
		t.Errorf("close after cancel: %v", err)
	}
}
