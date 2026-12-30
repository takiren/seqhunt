package endtoend

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/takiren/seqhunt/internal/engine"
	"github.com/takiren/seqhunt/internal/migration"
	"github.com/takiren/seqhunt/internal/postgres"
	"github.com/takiren/seqhunt/internal/seed"
)

// verify raises an exception if the rows are not as they should be.
const verify = `
DO $$
DECLARE
	k record;
	n bigint;
BEGIN
	-- Adding a foreign key again checks all rows.
	FOR k IN SELECT conrelid::regclass AS tab, pg_get_constraintdef(oid) AS def FROM pg_constraint WHERE contype = 'f' LOOP
		EXECUTE format('ALTER TABLE %s ADD %s', k.tab, k.def);
	END LOOP;

	FOR k IN SELECT * FROM (VALUES
		('roles', 2), ('teams', 300), ('users', 1000), ('profiles', 1000), ('memberships', 1000),
		('events', 1000), ('bookings', 1000), ('settings', 5), ('logs', 0),
		('accounts', 1000), ('slugs', 1000), ('cats', 2), ('animals', 12), ('posts', 1000), ('cars', 1000), ('vehicles', 2000)) AS v(tab, want)
	LOOP
		EXECUTE format('SELECT count(*) FROM %I', k.tab) INTO n;
		ASSERT n = k.want, format('%s has %s rows', k.tab, n);
	END LOOP;

	ASSERT (SELECT count(DISTINCT status) = 3 AND count(DISTINCT mood) = 2 AND count(DISTINCT role) = 2 FROM users), 'values';
	ASSERT (SELECT count(*) BETWEEN 50 AND 150 FROM users WHERE age IS NULL), 'nulls';
	ASSERT (SELECT count(*) > 0 FROM active_users), 'materialized view';
	ASSERT (SELECT count(*) = 1 AND (SELECT count(*) > 300 FROM prices WHERE NOT is_current) FROM prices WHERE is_current), 'prices';
	ASSERT (SELECT count(*) = 2 FROM pg_index WHERE indisunique AND indpred IS NOT NULL), 'partial indexes';
	ASSERT (SELECT count(*) BETWEEN 50 AND 150 FROM accounts WHERE deleted_at IS NULL), 'open accounts';
	ASSERT (SELECT bool_and(email_length = length(email)) FROM users), 'generated column';
	ASSERT (SELECT reltuples = 1000 AND relallvisible = relpages FROM pg_class WHERE relname = 'users'), 'statistics';
	-- What the rows satisfy is back, and only that.
	ASSERT (SELECT count(*) = 2 FROM pg_constraint WHERE conrelid = 'users'::regclass AND contype = 'c'), 'checks';
	ASSERT (SELECT count(*) = 2 FROM pg_constraint WHERE conname = 'wheels_exist'), 'inherited check';
	ASSERT (SELECT count(*) = 0 FROM pg_constraint WHERE conname = 'events_in_order'), 'violated check';
END $$;`

func TestPostgreSQLSeedRows(t *testing.T) {
	schema, err := os.ReadFile("seed/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{"postgres:16-alpine", postgres.Engine{}.DefaultImage()} {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			server, err := postgres.Engine{}.Start(ctx, image)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = server.Close() }()
			db, err := server.CreateDatabase(ctx, "seed")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Apply(ctx, migration.Script{SQL: string(schema)}); err != nil {
				t.Fatal(err)
			}
			result, err := db.(engine.Seeder).Seed(ctx, seed.Options{
				Rows: 1000, Tables: map[string]int{"teams": 300, "public.settings": 5, "animals": 10, "typo": 1},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Apply(ctx, migration.Script{SQL: verify}); err != nil {
				t.Error(err)
			}

			if want := []string{"animals", "public.settings", "teams"}; !slices.Equal(result.Tables, want) {
				t.Errorf("found the tables %q, want %q", result.Tables, want)
			}
			warnings := strings.Join(result.Warnings, "\n")
			t.Log(warnings)
			for _, want := range []string{"events.shape is always NULL", "logs stays empty", "events_in_order", "domain public.shout", "broken_view", "domain public.tag may not", "partial index prices_current_idx"} {
				if !strings.Contains(warnings, want) {
					t.Errorf("no warning has %q", want)
				}
			}
			if len(result.Warnings) != 7 {
				t.Errorf("got %d warnings, want 7", len(result.Warnings))
			}
		})
	}
}
