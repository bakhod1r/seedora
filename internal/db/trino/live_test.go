// The Trino driver against a real coordinator.
//
// It needs one, so it runs only when a DSN names it. Skip when unset, but Fatal
// rather than Skip once a DSN is given: somebody who sets it wants this run,
// and skipping on a bad connection is how a suite stays green without ever
// having executed.
//
//	make trino-up
//	SEEDORA_TEST_TRINO='trino://test@127.0.0.1:18080?catalog=memory&schema=seedora_test' go test ./internal/db/trino/
//
// The catalog is `memory`, which is the only connector the stock image carries
// that accepts a write. What it cannot do — DELETE — is itself worth testing:
// Trino's capabilities are the connector's, and a driver that assumes
// otherwise fails in the field rather than here.
package trino_test

import (
	"context"
	"errors"
	"iter"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bakhod1r/seedora/internal/db"
	_ "github.com/bakhod1r/seedora/internal/db/trino"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
)

const schema = `CREATE TABLE users (
	id bigint,
	email varchar(120),
	score double,
	amount decimal(10,2),
	created timestamp(3),
	flag boolean
)`

func live(t *testing.T) (context.Context, db.Driver) {
	t.Helper()
	dsn := os.Getenv("SEEDORA_TEST_TRINO")
	if dsn == "" {
		t.Skip("set SEEDORA_TEST_TRINO to a Trino this test may destroy")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Trino is not reachable at the DSN in SEEDORA_TEST_TRINO: %v", err)
	}
	t.Cleanup(func() { d.Close(context.Background()) })

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`DROP TABLE IF EXISTS users`, schema} {
		if err := tx.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	return ctx, d
}

func usersTable(t *testing.T, ctx context.Context, d db.Driver) (*model.Schema, *model.Table) {
	t.Helper()
	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tb := s.Table("users")
	if tb == nil {
		t.Fatal("introspection did not find the users table")
	}
	return s, tb
}

func rowsFor(n int) db.SliceSource {
	out := db.SliceSource{}
	for i := 1; i <= n; i++ {
		out = append(out, map[string]any{
			"id": int64(i), "email": "a@b.c", "score": 1.5,
			"amount": 12.34, "created": time.Now().UTC(), "flag": true,
		})
	}
	return out
}

var allCols = []string{"id", "email", "score", "amount", "created", "flag"}

// Trino's catalog is per connector and its information_schema carries every
// schema in the catalog at once, so reading the right table is not a given.
func TestLiveIntrospectionReadsTheTable(t *testing.T) {
	ctx, d := live(t)
	_, tb := usersTable(t, ctx, d)

	want := map[string]string{
		// varchar is already the ANSI spelling, so it is kept rather than
		// renamed the way ClickHouse's String is.
		"id": "bigint", "email": "varchar", "score": "double",
		"amount": "decimal", "created": "timestamp", "flag": "boolean",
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
	// Trino has no primary keys, no unique constraints and no foreign keys.
	// Reporting one would be inventing a constraint the engine will not
	// enforce, which is worse than reporting none.
	if len(tb.PrimaryKey) != 0 {
		t.Errorf("a primary key was reported on an engine that has none: %v", tb.PrimaryKey)
	}
}

// The bulk path is a rendered multi-row INSERT, not a parameter bind: the Go
// client refuses a float64 parameter and puts a prepared statement in an HTTP
// header. Both are why the values are rendered here, and this is what says the
// rendering is right.
func TestLiveInsertWritesEveryRow(t *testing.T) {
	ctx, d := live(t)
	_, tb := usersTable(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n, err := tx.Insert(ctx, tb, allCols, rowsFor(2500))
	if err != nil {
		t.Fatal(err)
	}
	if n != 2500 {
		t.Errorf("the driver reported %d rows, want 2500", n)
	}

	keys, err := tx.ReadKeys(ctx, tb, "id", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 3 {
		t.Errorf("read back %d keys, want 3", len(keys))
	}

	// Counted in the engine rather than taken from the driver's own answer.
	fresh, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := fresh.Table("users").ExistingRows; got != 2500 {
		t.Errorf("the table holds %d rows, want 2500", got)
	}
}

// The whole tool against this engine: infer a plan from the live catalog and
// seed it.
func TestLiveSeedRunFillsTheTable(t *testing.T) {
	ctx, d := live(t)
	s, _ := usersTable(t, ctx, d)

	p := plan.Infer(s)
	p.Tables["users"].Rows = 5000

	res, err := seed.Run(ctx, d, s, p, seed.Options{Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 5000 {
		t.Errorf("the run reported %d rows, want 5000", res.Rows)
	}

	fresh, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := fresh.Table("users").ExistingRows; got != 5000 {
		t.Errorf("the table holds %d rows, want 5000", got)
	}
}

// Rollback is the promise this engine cannot keep — the Go client refuses
// Begin outright, so every statement is its own committed unit — and the
// driver says so rather than returning nil. Nothing had ever run this against
// a live coordinator.
func TestLiveRollbackReportsWhatIsAlreadyPermanent(t *testing.T) {
	ctx, d := live(t)
	_, tb := usersTable(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Insert(ctx, tb, allCols, rowsFor(100)); err != nil {
		t.Fatal(err)
	}

	err = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("Rollback returned nil after writing 100 rows")
	}
	for _, want := range []string{"cannot be rolled back", "rows are inserted"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}

	// The rows it named are really still there.
	fresh, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := fresh.Table("users").ExistingRows; got != 100 {
		t.Errorf("after the refused rollback the table holds %d rows, want the 100 it named", got)
	}

	// A transaction that changed nothing has nothing to report.
	empty, _ := d.Begin(ctx)
	if err := empty.Rollback(ctx); err != nil {
		t.Errorf("an empty rollback should be silent: %v", err)
	}

	// And the seeder's deferred Rollback must stay quiet after a Commit, or
	// every successful run would end with an error.
	done, _ := d.Begin(ctx)
	if _, err := done.Insert(ctx, tb, allCols, rowsFor(1)); err != nil {
		t.Fatal(err)
	}
	if err := done.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := done.Rollback(ctx); err != nil {
		t.Errorf("rollback after commit should be a no-op: %v", err)
	}
}

// What a catalog cannot do is the connector's answer, not Trino's. The memory
// connector takes writes and refuses deletes, so a truncate against it must
// fail with an error that says where to look — not with a bare SQL error.
func TestLiveTruncateSaysWhichConnectorRefused(t *testing.T) {
	ctx, d := live(t)
	_, tb := usersTable(t, ctx, d)

	tx, _ := d.Begin(ctx)
	err := tx.Truncate(ctx, tb)
	if err == nil {
		t.Skip("this catalog's connector supports DELETE, so there is nothing to report")
	}
	if !strings.Contains(err.Error(), "connector") {
		t.Errorf("the refusal does not point at the connector: %v", err)
	}
}

// A generator that fails part way must fail the insert. The stream stops
// yielding when it breaks, which without the check is indistinguishable from a
// stream that finished.
func TestLiveAFailedGeneratorFailsTheInsert(t *testing.T) {
	ctx, d := live(t)
	_, tb := usersTable(t, ctx, d)

	tx, _ := d.Begin(ctx)
	if _, err := tx.Insert(ctx, tb, []string{"id"}, badSource{}); err == nil {
		t.Fatal("a failed generator was reported as a successful insert")
	} else if !strings.Contains(err.Error(), "generator blew up") {
		t.Errorf("the generator's own error was swallowed: %v", err)
	}
}

type badSource struct{}

func (badSource) Rows() iter.Seq[map[string]any] {
	return func(yield func(map[string]any) bool) {
		yield(map[string]any{"id": int64(1)})
	}
}
func (badSource) Err() error { return errors.New("generator blew up") }
