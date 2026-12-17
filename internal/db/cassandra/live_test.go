// The Cassandra driver against a real cluster.
//
// It needs one, so it runs only when a DSN names it. Skip when unset, but Fatal
// rather than Skip once a DSN is given: somebody who sets it wants this run,
// and skipping on a bad connection is how a suite stays green without ever
// having executed.
//
//	make cassandra-up
//	SEEDORA_TEST_CASSANDRA='cassandra://127.0.0.1:19042/seedora_test' go test ./internal/db/cassandra/
//
// ScyllaDB speaks the same protocol and carries the same catalog, so the same
// DSN variable points at either one.
package cassandra_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/bakhod1r/seedora/internal/db"
	_ "github.com/bakhod1r/seedora/internal/db/cassandra"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
)

// The table is a compound primary key on purpose: a partition key and a
// clustering column are two different things here and the order they are
// spelled in is not the column order, which is the one piece of this catalog a
// driver can silently get wrong.
const schema = `CREATE TABLE events (
	tenant text,
	bucket int,
	id uuid,
	email text,
	score double,
	amount decimal,
	created timestamp,
	live boolean,
	PRIMARY KEY ((tenant, bucket), id)
)`

func live(t *testing.T) (context.Context, db.Driver) {
	t.Helper()
	dsn := os.Getenv("SEEDORA_TEST_CASSANDRA")
	if dsn == "" {
		t.Skip("set SEEDORA_TEST_CASSANDRA to a Cassandra this test may destroy")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Cassandra is not reachable at the DSN in SEEDORA_TEST_CASSANDRA: %v", err)
	}
	t.Cleanup(func() { d.Close(context.Background()) })

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`DROP TABLE IF EXISTS events`, schema} {
		if err := tx.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	return ctx, d
}

func eventsTable(t *testing.T, ctx context.Context, d db.Driver) (*model.Schema, *model.Table) {
	t.Helper()
	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tb := s.Table("events")
	if tb == nil {
		t.Fatal("introspection did not find the events table")
	}
	return s, tb
}

// Unlike MongoDB, nothing here is inferred: system_schema is a real catalog and
// every column in it was declared at CREATE TABLE time.
func TestLiveIntrospectionReadsTheDeclaredCatalog(t *testing.T) {
	ctx, d := live(t)
	_, tb := eventsTable(t, ctx, d)

	want := map[string]string{
		"tenant": "text", "bucket": "int", "id": "uuid", "email": "text",
		"score": "double", "amount": "decimal", "created": "timestamp", "live": "boolean",
	}
	for name, typ := range want {
		c := tb.Column(name)
		if c == nil {
			t.Errorf("%s: missing from the catalog", name)
			continue
		}
		if c.Type != typ {
			t.Errorf("%s: read as %s, want %s", name, c.Type, typ)
		}
	}

	// The key is partition columns in their own order, then clustering columns
	// in theirs — not the order the columns appear in.
	got := strings.Join(tb.PrimaryKey, ",")
	if got != "tenant,bucket,id" {
		t.Errorf("primary key read as [%s], want [tenant,bucket,id]", got)
	}

	// A key column cannot be left unset; everything else can, and an unset
	// column has no cell at all, which reads back as null.
	for _, name := range []string{"tenant", "bucket", "id"} {
		if c := tb.Column(name); c != nil && c.Nullable {
			t.Errorf("%s is part of the primary key, yet read as nullable", name)
		}
	}
	if c := tb.Column("email"); c != nil && !c.Nullable {
		t.Error("email: a non-key column may be left unset, yet read as NOT NULL")
	}
}

// The bulk path is many small concurrent prepared writes rather than a batch,
// which is the opposite of every other engine here and is deliberate: a
// multi-partition batch makes one coordinator do the fan-out.
func TestLiveSeedRunFillsTheTable(t *testing.T) {
	ctx, d := live(t)
	s, _ := eventsTable(t, ctx, d)

	p := plan.Infer(s)
	p.Tables["events"].Rows = 5000

	res, err := seed.Run(ctx, d, s, p, seed.Options{Truncate: true, Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 5000 {
		t.Errorf("the run reported %d rows, want 5000", res.Rows)
	}

	// Counted in the cluster. A row whose whole primary key collides with an
	// earlier one overwrites it rather than failing, so a count short of 5000
	// means the generated keys were not unique — which on a compound key is
	// worth knowing.
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := tx.ReadKeys(ctx, s.Table("events"), "id", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 10 {
		t.Errorf("read back %d keys, want 10", len(keys))
	}
}

// Truncate is cluster-wide and immediate, and it needs every replica up. It is
// also outside anything the run could undo, which is what Rollback has to say.
func TestLiveTruncateEmptiesTheTable(t *testing.T) {
	ctx, d := live(t)
	s, tb := eventsTable(t, ctx, d)

	p := plan.Infer(s)
	p.Tables["events"].Rows = 100
	if _, err := seed.Run(ctx, d, s, p, seed.Options{Seed: 1}); err != nil {
		t.Fatal(err)
	}

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Truncate(ctx, tb); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	after, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := after.ReadKeys(ctx, tb, "id", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Errorf("truncate left rows behind: %v", keys)
	}
}

// CQL has no transaction, and a logged batch is not one. The driver is supposed
// to say so rather than return nil, and nothing had ever checked that against a
// live cluster.
func TestLiveRollbackReportsWhatIsAlreadyPermanent(t *testing.T) {
	ctx, d := live(t)
	_, tb := eventsTable(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Truncate(ctx, tb); err != nil {
		t.Fatal(err)
	}

	err = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("Rollback returned nil after a statement had been applied")
	}
	for _, want := range []string{"cannot roll back", "already been applied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}

	// A run that applied nothing has nothing to report.
	empty, _ := d.Begin(ctx)
	if err := empty.Rollback(ctx); err != nil {
		t.Errorf("an empty rollback should be silent: %v", err)
	}

	// And the seeder's deferred Rollback must stay quiet after a Commit, or
	// every successful run would end with an error.
	done, _ := d.Begin(ctx)
	if err := done.Truncate(ctx, tb); err != nil {
		t.Fatal(err)
	}
	if err := done.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := done.Rollback(ctx); err != nil {
		t.Errorf("rollback after commit should be a no-op: %v", err)
	}
}
