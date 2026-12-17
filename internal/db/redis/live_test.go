// The Redis driver against a real server.
//
// It needs one, so it runs only when a DSN names it. Skip when unset, but Fatal
// rather than Skip once a DSN is given: somebody who sets it wants this run,
// and skipping on a bad connection is how a suite stays green without ever
// having executed.
//
//	make redis-up
//	SEEDORA_TEST_REDIS='redis://127.0.0.1:16379/0' go test ./internal/db/redis/
//
// This driver is the odd one out and the tests say so. Introspect refuses —
// there is no schema to read and inventing one from key prefixes would be a
// fabrication — so everything below works from a schema written by hand, which
// is what a key template would eventually produce.
package redis_test

import (
	"context"
	"os"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"

	"github.com/bakhod1r/seedora/internal/db"
	_ "github.com/bakhod1r/seedora/internal/db/redis"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
)

// users is the schema a key template would produce: a name, a key column, and
// the fields a record has. Nothing in Redis could have told us this.
func users() *model.Schema {
	return &model.Schema{
		Enums: map[string]model.Values{},
		Tables: []*model.Table{{
			Name:       "users",
			PrimaryKey: []string{"id"},
			Columns: []*model.Column{
				{Name: "id", Type: "bigint"},
				{Name: "email", Type: "varchar", MaxLen: 120},
				{Name: "city", Type: "varchar", MaxLen: 60, Nullable: true},
			},
		}},
	}
}

func live(t *testing.T) (context.Context, db.Driver, *goredis.Client) {
	t.Helper()
	dsn := os.Getenv("SEEDORA_TEST_REDIS")
	if dsn == "" {
		t.Skip("set SEEDORA_TEST_REDIS to a Redis this test may destroy")
	}
	ctx := context.Background()

	opts, err := goredis.ParseURL(dsn)
	if err != nil {
		t.Fatal(err)
	}
	raw := goredis.NewClient(opts)
	if err := raw.Ping(ctx).Err(); err != nil {
		t.Fatalf("Redis is not reachable at the DSN in SEEDORA_TEST_REDIS: %v", err)
	}
	// The database named by the DSN is one these tests may destroy.
	if err := raw.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })

	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close(context.Background()) })
	return ctx, d, raw
}

// The refusal is the feature. Splitting keys on ':' and calling the prefixes
// tables would produce something that looks like a catalog and is a guess —
// `user:1` and `user:1:sessions` share a prefix and are not the same thing —
// and the user could not tell which they had been given.
func TestLiveIntrospectRefusesRatherThanGuessing(t *testing.T) {
	ctx, d, raw := live(t)

	// A keyspace that a prefix-splitting introspection would happily turn into
	// tables. It must still refuse.
	for _, k := range []string{"user:1", "user:1:sessions", "cart:9", "flat-key"} {
		if err := raw.Set(ctx, k, "x", 0).Err(); err != nil {
			t.Fatal(err)
		}
	}

	s, err := d.Introspect(ctx)
	if err == nil {
		t.Fatal("Introspect invented a schema for an engine that has none")
	}
	for _, want := range []string{"no schema", "key template"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
	// And it hands back an empty schema rather than a partial one, so a caller
	// that ignores the error still gets nothing rather than a fabrication.
	if s == nil || len(s.Tables) != 0 {
		t.Errorf("the refusal came with %d tables", len(s.Tables))
	}
}

// Given a schema, the rest of the driver works: this is the half that a key
// template would sit on top of.
func TestLiveSeedRunWritesOneHashPerRow(t *testing.T) {
	ctx, d, raw := live(t)
	s := users()

	p := plan.Infer(s)
	p.Tables["users"].Rows = 500

	res, err := seed.Run(ctx, d, s, p, seed.Options{Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 500 {
		t.Errorf("the run reported %d rows, want 500", res.Rows)
	}

	keys, err := raw.Keys(ctx, "users:*").Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 500 {
		t.Errorf("the keyspace holds %d keys under users:*, want 500", len(keys))
	}

	// A row is a hash, which is the only Redis type it maps onto without losing
	// the field names.
	typ, err := raw.Type(ctx, keys[0]).Result()
	if err != nil {
		t.Fatal(err)
	}
	if typ != "hash" {
		t.Errorf("a row was written as a %s, want a hash", typ)
	}
	fields, err := raw.HGetAll(ctx, keys[0]).Result()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"id", "email"} {
		if fields[f] == "" {
			t.Errorf("the hash has no %s: %v", f, fields)
		}
	}
	// The key is `table:<primary key>`, which is the convention nearly every
	// application already uses — so the id in the key and the id in the hash
	// have to agree.
	if !strings.HasSuffix(keys[0], ":"+fields["id"]) {
		t.Errorf("key %q does not carry the row's id %q", keys[0], fields["id"])
	}
}

// Truncate removes the table's prefix and nothing else, which is the clearest
// illustration of what having no schema costs: a prefix is not a table, and
// the only thing the driver can promise is that it stays inside one.
func TestLiveTruncateStaysInsideThePrefix(t *testing.T) {
	ctx, d, raw := live(t)
	s := users()

	p := plan.Infer(s)
	p.Tables["users"].Rows = 200
	if _, err := seed.Run(ctx, d, s, p, seed.Options{Seed: 3}); err != nil {
		t.Fatal(err)
	}
	// Something the application put there, under a different prefix.
	if err := raw.Set(ctx, "sessions:abc", "keep me", 0).Err(); err != nil {
		t.Fatal(err)
	}

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Truncate(ctx, s.Tables[0]); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	left, err := raw.Keys(ctx, "users:*").Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("truncate left %d keys under the prefix", len(left))
	}
	if raw.Get(ctx, "sessions:abc").Val() != "keep me" {
		t.Error("truncate deleted a key outside the table's prefix")
	}
}

// ReadKeys is a walk of the keyspace, since there is no index to consult. It is
// what makes a child table's foreign keys point at rows that exist.
func TestLiveReadKeysWalksThePrefix(t *testing.T) {
	ctx, d, _ := live(t)
	s := users()

	p := plan.Infer(s)
	p.Tables["users"].Rows = 50
	if _, err := seed.Run(ctx, d, s, p, seed.Options{Seed: 5}); err != nil {
		t.Fatal(err)
	}

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	keys, err := tx.ReadKeys(ctx, s.Tables[0], "id", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 10 {
		t.Errorf("read back %d ids, want 10", len(keys))
	}
	for _, k := range keys {
		if k == nil || k == "" {
			t.Errorf("an empty id came back: %v", keys)
			break
		}
	}
}

// MULTI/EXEC is isolation, not atomicity: there is no undo, a command that
// fails at runtime does not abort the ones around it, and DISCARD only helps
// before EXEC. The driver says so rather than returning nil.
func TestLiveRollbackReportsWhatIsAlreadyPermanent(t *testing.T) {
	ctx, d, raw := live(t)
	s := users()

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := db.SliceSource{}
	for i := range 100 {
		rows = append(rows, map[string]any{"id": int64(i), "email": "a@b.c"})
	}
	if _, err := tx.Insert(ctx, s.Tables[0], []string{"id", "email"}, rows); err != nil {
		t.Fatal(err)
	}

	err = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("Rollback returned nil after writing 100 hashes")
	}
	for _, want := range []string{"cannot roll back", "already been applied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
	// The keys it refused to undo are really still there.
	n, err := raw.Keys(ctx, "users:*").Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(n) != 100 {
		t.Errorf("the refusal named 100 commands but the keyspace holds %d keys", len(n))
	}

	empty, _ := d.Begin(ctx)
	if err := empty.Rollback(ctx); err != nil {
		t.Errorf("an empty rollback should be silent: %v", err)
	}
}
