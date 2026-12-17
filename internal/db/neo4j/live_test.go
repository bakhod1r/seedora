// The Neo4j driver against a real database.
//
// It needs one, so it runs only when a DSN names it. Skip when unset, but Fatal
// rather than Skip once a DSN is given: somebody who sets it wants this run,
// and skipping on a bad connection is how a suite stays green without ever
// having executed.
//
//	make neo4j-up
//	SEEDORA_TEST_NEO4J='neo4j://neo4j:seedora-test@127.0.0.1:17687' go test ./internal/db/neo4j/
package neo4j_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/bakhod1r/seedora/internal/db"
	_ "github.com/bakhod1r/seedora/internal/db/neo4j"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
)

// The fixture is a graph, not a table: two labels with properties of every type
// the procedures report, and a relationship between them. A label's properties
// are reported from the nodes that exist, so they have to exist first — a label
// with no nodes reports nothing at all.
var fixture = []string{
	`MATCH (n) DETACH DELETE n`,
	// The second half of these have deliberately meaningless names. A property
	// called `email` gets its generator from the name whatever its type is, so
	// a well-named fixture proves nothing about whether the type was
	// understood — which is the thing that has gone wrong on every other
	// non-relational engine here.
	`CREATE (u:User {email: 'a@b.c', age: 30, score: 1.5, live: true, joined: datetime(),
	                 zzz: 'abc', qqq: 7, www: 1.5, eee: true, rrr: datetime()})`,
	`CREATE (p:Post {title: 'hello', words: 120})`,
	`MATCH (u:User), (p:Post) CREATE (u)-[:WROTE {at: datetime()}]->(p)`,
}

func live(t *testing.T) (context.Context, db.Driver) {
	t.Helper()
	dsn := os.Getenv("SEEDORA_TEST_NEO4J")
	if dsn == "" {
		t.Skip("set SEEDORA_TEST_NEO4J to a Neo4j this test may destroy")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Neo4j is not reachable at the DSN in SEEDORA_TEST_NEO4J: %v", err)
	}
	t.Cleanup(func() { d.Close(context.Background()) })

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range fixture {
		if err := tx.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return ctx, d
}

func schemaOf(t *testing.T, ctx context.Context, d db.Driver) *model.Schema {
	t.Helper()
	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func tableNamed(t *testing.T, s *model.Schema, name string) *model.Table {
	t.Helper()
	for _, tb := range s.Tables {
		if tb.Name == name {
			return tb
		}
	}
	t.Fatalf("introspection did not find %s", name)
	return nil
}

// A graph has no tables, so the mapping is decided rather than read: a node
// label is a table and its property keys are the columns. The database does the
// inferring — `db.schema.nodeTypeProperties` walks what is stored — which is
// still inference and not a declared schema.
func TestLiveALabelIsATable(t *testing.T) {
	ctx, d := live(t)
	s := schemaOf(t, ctx, d)

	user := tableNamed(t, s, "User")
	for _, name := range []string{"email", "age", "score", "live", "joined", "zzz", "qqq"} {
		if user.Column(name) == nil {
			t.Errorf("User.%s: the procedure did not report it", name)
		}
	}
	if user.ExistingRows != 1 {
		t.Errorf("User holds 1 node, introspection says %d", user.ExistingRows)
	}
	if tableNamed(t, s, "Post").Column("title") == nil {
		t.Error("Post.title: missing")
	}

	// A relationship type is introspected too, and kept apart from the labels
	// so the UI can tell them apart.
	wrote := tableNamed(t, s, "WROTE")
	if wrote.Schema != "relationship" {
		t.Errorf("WROTE is a relationship type, reported under schema %q", wrote.Schema)
	}
}

// Every property has to reach a generator. The type names here are the
// procedures' own — `String`, `Long`, `DateTime` — and an unrecognised type is
// not merely unclassified but skipped, so the property would be absent from
// every node the seeder creates.
func TestLiveEveryPropertyGetsAGenerator(t *testing.T) {
	ctx, d := live(t)
	s := schemaOf(t, ctx, d)
	p := plan.Infer(s)

	var skipped []string
	for _, tb := range s.Tables {
		if tb.Schema == "relationship" {
			continue
		}
		tp := p.Tables[tb.Name]
		if tp == nil {
			t.Fatalf("the inferred plan has no entry for %s", tb.Name)
		}
		for _, c := range tb.Columns {
			cp := tp.Columns[c.Name]
			if cp == nil || cp.Generator == "" || cp.Skip {
				skipped = append(skipped, tb.Name+"."+c.Name+" ("+c.Native+")")
			}
		}
	}
	if len(skipped) > 0 {
		t.Errorf("these properties would be absent from every node: %s", strings.Join(skipped, ", "))
	}

	// And the generator has to suit the type, which is the failure this engine
	// hides: Neo4j stores whatever it is given, so a text generator on a `Long`
	// property produces a graph that is wrong rather than a run that fails.
	user := tableNamed(t, s, "User")
	numeric := map[string]bool{"int": true, "float": true}
	for _, name := range []string{"qqq", "www", "age", "score"} {
		cp := p.Tables["User"].Columns[name]
		if cp == nil {
			t.Errorf("User.%s: no plan entry", name)
			continue
		}
		if !numeric[cp.Generator] {
			t.Errorf("User.%s is %s, yet the generator is %q — Neo4j would store that without complaint",
				name, user.Column(name).Native, cp.Generator)
		}
	}
}

// The whole tool against this engine: infer a plan, seed it, and count the
// nodes the database actually holds.
func TestLiveSeedRunCreatesNodes(t *testing.T) {
	ctx, d := live(t)
	s := schemaOf(t, ctx, d)

	p := plan.Infer(s)
	for name, tp := range p.Tables {
		tp.Rows = 0
		if name == "User" {
			tp.Rows = 2000
		}
	}

	res, err := seed.Run(ctx, d, s, p, seed.Options{Truncate: true, Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 2000 {
		t.Errorf("the run reported %d nodes, want 2000", res.Rows)
	}

	fresh := schemaOf(t, ctx, d)
	if got := tableNamed(t, fresh, "User").ExistingRows; got != 2000 {
		t.Errorf("the label holds %d nodes, want 2000", got)
	}

	// The properties are really on the nodes, not merely planned for.
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for _, prop := range []string{"email", "age", "joined"} {
		keys, err := tx.ReadKeys(ctx, tableNamed(t, fresh, "User"), prop, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(keys) == 0 {
			t.Errorf("no seeded node carries %s", prop)
		}
	}
}

// A relationship needs two endpoint nodes, and a row of generated values names
// neither. Creating a heap of disconnected nothing would be worse than
// refusing.
func TestLiveARelationshipTypeCannotBeSeeded(t *testing.T) {
	ctx, d := live(t)
	s := schemaOf(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	rows := db.SliceSource{{"at": "2026-01-01T00:00:00Z"}}
	_, err = tx.Insert(ctx, tableNamed(t, s, "WROTE"), []string{"at"}, rows)
	if err == nil {
		t.Fatal("a relationship type was seeded, which cannot produce a connected graph")
	}
	if !strings.Contains(err.Error(), "relationship") {
		t.Errorf("the refusal does not say why: %v", err)
	}
}

// This is the one engine on the non-relational list whose transaction needs no
// apology, and that is worth checking rather than asserting: Rollback really
// undoes the writes.
func TestLiveRollbackReallyUndoesTheWrites(t *testing.T) {
	ctx, d := live(t)
	s := schemaOf(t, ctx, d)
	user := tableNamed(t, s, "User")
	before := user.ExistingRows

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := db.SliceSource{}
	for i := range 500 {
		rows = append(rows, map[string]any{"email": "a@b.c", "age": int64(i), "live": true})
	}
	n, err := tx.Insert(ctx, user, []string{"email", "age", "live"}, rows)
	if err != nil {
		t.Fatal(err)
	}
	if n != 500 {
		t.Errorf("the driver reported %d nodes, want 500", n)
	}
	// Inside the transaction the new nodes are visible to this session.
	keys, err := tx.ReadKeys(ctx, user, "age", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) < 500 {
		t.Errorf("the uncommitted nodes are not visible to their own transaction: %d", len(keys))
	}

	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("Neo4j has real transactions, yet Rollback said: %v", err)
	}

	after := tableNamed(t, schemaOf(t, ctx, d), "User").ExistingRows
	if after != before {
		t.Errorf("the rollback left %d nodes behind", after-before)
	}
}

// Deleting a node that is still connected is refused without DETACH, and in a
// graph most nodes are connected.
func TestLiveTruncateDetachesFirst(t *testing.T) {
	ctx, d := live(t)
	s := schemaOf(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// User is connected to Post by WROTE, which is exactly the case a plain
	// DELETE refuses.
	if err := tx.Truncate(ctx, tableNamed(t, s, "User")); err != nil {
		t.Fatalf("truncating a connected label: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	// The label is gone from introspection rather than reported empty, and that
	// is Neo4j rather than a bug: `db.schema.nodeTypeProperties` walks the
	// nodes that exist, so a label with none has no properties to report and no
	// row to report them on. Emptiness is read as absence here.
	for _, tb := range schemaOf(t, ctx, d).Tables {
		if tb.Name == "User" && tb.Schema != "relationship" {
			t.Errorf("truncate left %d nodes", tb.ExistingRows)
		}
	}

	// Counted directly, since introspection can no longer answer it.
	tx2, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx)
	keys, err := tx2.ReadKeys(ctx, tableNamed(t, s, "User"), "email", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Errorf("truncate left nodes behind: %v", keys)
	}
}
