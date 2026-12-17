// The ClickHouse driver against a real server.
//
// It needs one, so it runs only when a DSN names it — the same bargain the
// engine tests under tests/ strike. Skip when unset, but Fatal rather than Skip
// once a DSN is given: somebody who sets it wants this run, and skipping on a
// bad connection is how a suite stays green without ever having executed.
//
//	make clickhouse-up
//	SEEDORA_TEST_CLICKHOUSE='clickhouse://default:seedora@127.0.0.1:19000/seedora_test' go test ./internal/db/clickhouse/
package clickhouse_test

import (
	"context"
	"errors"
	"iter"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bakhod1r/seedora/internal/db"
	_ "github.com/bakhod1r/seedora/internal/db/clickhouse"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
)

// The schema is everything about ClickHouse that is not like the other
// engines: a dictionary-encoded string, an inline enum, a materialised column
// that cannot be written, a fixed-width string with a default, and the decimal
// that the native protocol refuses to take a float for.
const schema = `CREATE TABLE users (
	id UInt64,
	email String,
	score Nullable(Float64),
	status Enum8('draft' = 1, 'sent' = 2),
	created DateTime64(3),
	tag LowCardinality(String),
	amount Decimal(10,2),
	owed Nullable(Decimal(10,2)),
	note FixedString(8) DEFAULT 'x',
	doubled UInt64 MATERIALIZED id * 2
) ENGINE = MergeTree ORDER BY id`

func live(t *testing.T) (context.Context, db.Driver) {
	t.Helper()
	dsn := os.Getenv("SEEDORA_TEST_CLICKHOUSE")
	if dsn == "" {
		t.Skip("set SEEDORA_TEST_CLICKHOUSE to a ClickHouse this test may destroy")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("ClickHouse is not reachable at the DSN in SEEDORA_TEST_CLICKHOUSE: %v", err)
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

// Introspection is where ClickHouse differs most, and every difference below
// costs the user a manual mapping — or a wrong one — if it is read wrong.
func TestLiveIntrospectionReadsTheTypesThatAreNotAnsi(t *testing.T) {
	ctx, d := live(t)
	s, tb := usersTable(t, ctx, d)

	want := map[string]struct{ typ, native string }{
		"id":      {"bigint", "UInt64"},
		"email":   {"text", "String"},
		"score":   {"double", "Nullable(Float64)"},
		"created": {"timestamp", "DateTime64(3)"},
		// A dictionary encoding says nothing about the value, so it reads as
		// the text it holds.
		"tag":    {"text", "LowCardinality(String)"},
		"amount": {"decimal", "Decimal(10, 2)"},
		"note":   {"text", "FixedString(8)"},
	}
	for name, w := range want {
		c := tb.Column(name)
		if c == nil {
			t.Errorf("%s: missing from the catalog", name)
			continue
		}
		if c.Type != w.typ || c.Native != w.native {
			t.Errorf("%s: read as %s/%s, want %s/%s", name, c.Type, c.Native, w.typ, w.native)
		}
	}

	if c := tb.Column("score"); c != nil && !c.Nullable {
		t.Error("score: Nullable(Float64) read as NOT NULL")
	}
	// ClickHouse spells an enum inline rather than as a named type, so one is
	// synthesised per column — the same thing the MySQL driver does.
	if c := tb.Column("status"); c == nil || c.EnumType == "" {
		t.Error("status: an inline Enum8 produced no enum type")
	} else if got := s.Enums[c.EnumType]; len(got) != 2 || got[0] != "draft" || got[1] != "sent" {
		t.Errorf("status: enum values %v, want [draft sent]", got)
	}
	// A MATERIALIZED column is computed by the server and rejects a write, so
	// seeding one is an error rather than a slow path.
	if c := tb.Column("doubled"); c == nil || !c.Generated {
		t.Error("doubled: a MATERIALIZED column was not marked generated")
	}
	if c := tb.Column("note"); c == nil || !c.HasDefault || c.MaxLen != 8 {
		t.Errorf("note: DEFAULT and the fixed width were not read: %+v", c)
	}
}

// A float into a Decimal column is what every money column in every schema
// produces, and the native protocol has no conversion for it: without the one
// in the driver, this fails the whole batch with "converting float64 to
// Decimal(10, 2) is unsupported".
func TestLiveDecimalColumnsTakeAGeneratedFloat(t *testing.T) {
	ctx, d := live(t)
	_, tb := usersTable(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := db.SliceSource{{
		"id": int64(1), "email": "a@b.c", "score": 1.5, "status": "draft",
		"created": time.Now().UTC(), "tag": "t",
		"amount": 12.34,
		// Nullable(Decimal) takes the same conversion, and a nil stays a NULL.
		"owed": nil,
	}}
	cols := []string{"id", "email", "score", "status", "created", "tag", "amount", "owed"}
	if _, err := tx.Insert(ctx, tb, cols, rows); err != nil {
		t.Fatalf("inserting a float into a Decimal column: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	tx2, _ := d.Begin(ctx)
	got, err := tx2.ReadKeys(ctx, tb, "amount", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("read back %d values, want 1", len(got))
	}
	// The value is what was sent, not a rounded or truncated version of it.
	if s := valueString(got[0]); s != "12.34" {
		t.Errorf("amount came back as %q, want \"12.34\"", s)
	}
}

func valueString(v any) string {
	type stringer interface{ String() string }
	if s, ok := v.(stringer); ok {
		return s.String()
	}
	return ""
}

// The whole tool against this engine, not just the driver: infer a plan from
// the live catalog, seed it, and read the rows back.
func TestLiveSeedRunFillsTheTable(t *testing.T) {
	ctx, d := live(t)
	s, tb := usersTable(t, ctx, d)

	p := plan.Infer(s)
	p.Tables["users"].Rows = 5000

	res, err := seed.Run(ctx, d, s, p, seed.Options{Truncate: true, Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 5000 {
		t.Errorf("the run reported %d rows, want 5000", res.Rows)
	}

	// Counted in the database rather than taken from the run's own summary.
	tx, _ := d.Begin(ctx)
	fresh, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	if got := fresh.Table("users").ExistingRows; got != 5000 {
		t.Errorf("the table holds %d rows, want 5000", got)
	}
	_ = tb
}

// Rollback is the promise this engine cannot keep, and the driver says so
// rather than returning nil. Nothing had ever run this against a live server.
func TestLiveRollbackReportsWhatIsAlreadyPermanent(t *testing.T) {
	ctx, d := live(t)
	_, tb := usersTable(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Truncate(ctx, tb); err != nil {
		t.Fatal(err)
	}
	rows := db.SliceSource{}
	for i := 1; i <= 100; i++ {
		rows = append(rows, map[string]any{
			"id": int64(i), "email": "a@b.c", "status": "draft",
			"created": time.Now().UTC(), "tag": "t", "amount": 1.25,
		})
	}
	cols := []string{"id", "email", "status", "created", "tag", "amount"}
	if _, err := tx.Insert(ctx, tb, cols, rows); err != nil {
		t.Fatal(err)
	}

	err = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("Rollback returned nil after writing 100 rows")
	}
	// The error is only useful if it says what is left behind.
	for _, want := range []string{"cannot be rolled back", "rows are inserted", "was emptied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}

	// A transaction that wrote nothing has nothing to report.
	empty, _ := d.Begin(ctx)
	if err := empty.Rollback(ctx); err != nil {
		t.Errorf("an empty rollback should be silent: %v", err)
	}

	// And the seeder's unconditional deferred Rollback must stay quiet after a
	// Commit, or every successful run would end with an error.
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
