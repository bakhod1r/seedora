// The MongoDB driver against a real server.
//
// It needs one, so it runs only when a DSN names it. Skip when unset, but Fatal
// rather than Skip once a DSN is given: somebody who sets it wants this run,
// and skipping on a bad connection is how a suite stays green without ever
// having executed.
//
//	make mongo-up
//	SEEDORA_TEST_MONGODB='mongodb://127.0.0.1:27018/seedora_test' go test ./internal/db/mongodb/
//
// Two deployments behave differently and both are worth running against. A
// standalone mongod has no oplog and so no transactions, and the driver writes
// without one; a replica set has them and a rollback really unwinds. Which one
// is on the other end is read from the server rather than assumed, and the
// tests assert whichever behaviour is the correct one for it.
package mongodb_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/bakhod1r/seedora/internal/db"
	_ "github.com/bakhod1r/seedora/internal/db/mongodb"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
)

// live connects both ways: through Seedora's driver, which is what is under
// test, and through the raw client, which is what sets the fixtures up and
// what counts the documents afterwards. What the tool believes it wrote is not
// evidence.
func live(t *testing.T) (context.Context, db.Driver, *mongo.Database) {
	t.Helper()
	dsn := os.Getenv("SEEDORA_TEST_MONGODB")
	if dsn == "" {
		t.Skip("set SEEDORA_TEST_MONGODB to a MongoDB this test may destroy")
	}
	ctx := context.Background()

	client, err := mongo.Connect(options.Client().ApplyURI(dsn))
	if err != nil {
		t.Fatalf("MongoDB is not reachable at the DSN in SEEDORA_TEST_MONGODB: %v", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		t.Fatalf("MongoDB is not reachable at the DSN in SEEDORA_TEST_MONGODB: %v", err)
	}
	t.Cleanup(func() { client.Disconnect(context.Background()) })

	name := dsn[strings.LastIndexByte(dsn, '/')+1:]
	if i := strings.IndexByte(name, '?'); i >= 0 {
		name = name[:i]
	}
	raw := client.Database(name)
	if err := raw.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	fixtures(t, ctx, raw)

	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close(context.Background()) })
	return ctx, d, raw
}

// fixtures builds the two collections that matter: one that declared a schema
// and one that never did.
func fixtures(t *testing.T, ctx context.Context, raw *mongo.Database) {
	t.Helper()

	// A $jsonSchema validator is a real declared schema — the server enforces
	// it, and `required` is a genuine NOT NULL.
	err := raw.CreateCollection(ctx, "users", options.CreateCollection().SetValidator(bson.M{
		"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": []string{"email", "age"},
			"properties": bson.M{
				"email": bson.M{"bsonType": "string"},
				"age":   bson.M{"bsonType": "int"},
				"city":  bson.M{"bsonType": "string"},
			},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	// events declares nothing, so everything Seedora reports about it is
	// inferred from the documents themselves. `note` is deliberately absent
	// from one of them: a field that is not in every document is nullable, and
	// that is the whole difference between the two paths.
	docs := []any{}
	for i := range 50 {
		doc := bson.M{"name": "click", "count": int32(i), "score": 1.5, "live": true}
		if i%2 == 0 {
			doc["note"] = "even"
		}
		docs = append(docs, doc)
	}
	if _, err := raw.Collection("events").InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
}

// transactional reports whether this deployment can start a transaction at all.
// A standalone mongod cannot, and the driver's fallback is the behaviour under
// test there.
func transactional(t *testing.T, ctx context.Context, raw *mongo.Database) bool {
	t.Helper()
	var hello bson.M
	if err := raw.Client().Database("admin").RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		t.Fatal(err)
	}
	_, isReplicaSet := hello["setName"]
	return isReplicaSet
}

func table(t *testing.T, s *model.Schema, name string) *model.Table {
	t.Helper()
	tb := s.Table(name)
	if tb == nil {
		t.Fatalf("introspection did not find %s", name)
	}
	return tb
}

// The declared path: a validator is read verbatim, because somebody wrote it
// down and the server enforces it.
func TestLiveAValidatorIsReadAsADeclaredSchema(t *testing.T) {
	ctx, d, _ := live(t)

	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	users := table(t, s, "users")

	want := map[string]struct {
		typ      string
		nullable bool
	}{
		"email": {"text", false},
		"age":   {"integer", false},
		// Declared but not required, which is the one thing a sample can never
		// tell you.
		"city": {"text", true},
	}
	for name, w := range want {
		c := users.Column(name)
		if c == nil {
			t.Errorf("%s: missing from the declared schema", name)
			continue
		}
		if c.Type != w.typ {
			t.Errorf("%s: read as %s, want %s", name, c.Type, w.typ)
		}
		if c.Nullable != w.nullable {
			t.Errorf("%s: nullable=%v, want %v", name, c.Nullable, w.nullable)
		}
	}
}

// The inferred path, which is the only driver here that has one: with no
// catalog and no validator, the fields are whatever the sampled documents
// happened to carry.
func TestLiveFieldsAreInferredFromTheDocuments(t *testing.T) {
	ctx, d, _ := live(t)

	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	events := table(t, s, "events")

	want := map[string]string{
		"name": "text", "count": "integer", "score": "double", "live": "boolean",
	}
	for name, typ := range want {
		c := events.Column(name)
		if c == nil {
			t.Errorf("%s: the sample did not find it", name)
			continue
		}
		if c.Type != typ {
			t.Errorf("%s: inferred as %s, want %s", name, c.Type, typ)
		}
		// Present in every document sampled is the strongest statement
		// inference can make, and it is not a declaration.
		if c.Nullable {
			t.Errorf("%s: in every document, yet inferred nullable", name)
		}
	}

	// A field only half the documents carry is nullable, and that is the whole
	// difference between reading a schema and guessing one.
	if c := events.Column("note"); c == nil {
		t.Error("note: the sample missed a field half the documents have")
	} else if !c.Nullable {
		t.Error("note: present in half the documents, yet inferred NOT NULL")
	}

	if events.ExistingRows != 50 {
		t.Errorf("the collection holds 50 documents, introspection says %d", events.ExistingRows)
	}
}

// The whole tool against this engine: infer a plan from what introspection
// found, seed it, and count the documents in the database rather than trusting
// the run's own summary.
func TestLiveSeedRunFillsACollection(t *testing.T) {
	ctx, d, raw := live(t)

	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Infer(s)
	for name, tp := range p.Tables {
		tp.Rows = 0
		if name == "users" {
			tp.Rows = 2000
		}
	}

	res, err := seed.Run(ctx, d, s, p, seed.Options{Truncate: true, Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 2000 {
		t.Errorf("the run reported %d documents, want 2000", res.Rows)
	}

	n, err := raw.Collection("users").CountDocuments(ctx, bson.D{})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2000 {
		t.Errorf("the collection holds %d documents, want 2000", n)
	}

	// The validator is enforced by the server, so 2000 documents landing at all
	// is evidence that what was generated satisfies the declared types. What it
	// does not prove is that the fields are the declared ones, so that is
	// checked directly.
	var doc bson.M
	if err := raw.Collection("users").FindOne(ctx, bson.D{}).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"email", "age"} {
		if _, ok := doc[field]; !ok {
			t.Errorf("a seeded document has no %s: %v", field, doc)
		}
	}
}

// Truncate is DeleteMany rather than Drop, and the difference is the validator:
// dropping the collection would take the only declared schema this engine has
// with it.
func TestLiveTruncateKeepsTheValidator(t *testing.T) {
	ctx, d, raw := live(t)

	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Truncate(ctx, table(t, s, "events")); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	n, err := raw.Collection("events").CountDocuments(ctx, bson.D{})
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("truncate left %d documents", n)
	}

	// users was not truncated, but the collection it would have dropped is the
	// one with the validator, so that is what is checked: it still declares a
	// schema after a run has been through the database.
	fresh, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := table(t, fresh, "users").Column("email"); c == nil || c.Nullable {
		t.Error("the validator did not survive: email is no longer a declared, required field")
	}
}

// Rollback means two different things here depending on the deployment, and the
// driver is supposed to report which one this run got. Neither had ever been
// checked against a live server.
func TestLiveRollbackDependsOnTheDeployment(t *testing.T) {
	ctx, d, raw := live(t)

	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	users := table(t, s, "users")

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := db.SliceSource{}
	for i := range 100 {
		rows = append(rows, map[string]any{"email": "a@b.c", "age": int32(i), "city": "Tashkent"})
	}
	if _, err := tx.Insert(ctx, users, []string{"email", "age", "city"}, rows); err != nil {
		t.Fatal(err)
	}

	err = tx.Rollback(ctx)
	n, cerr := raw.Collection("users").CountDocuments(ctx, bson.D{})
	if cerr != nil {
		t.Fatal(cerr)
	}

	if transactional(t, ctx, raw) {
		// A replica set has an oplog, so the rollback is real and silent.
		if err != nil {
			t.Errorf("a replica set can roll back, yet Rollback said: %v", err)
		}
		if n != 0 {
			t.Errorf("the rollback left %d documents behind", n)
		}
		return
	}

	// A standalone mongod has no transactions. Writing without one is the
	// deliberate fallback — refusing to seed a standalone would be the wrong
	// trade — but then Rollback must say what it could not undo rather than
	// returning nil.
	if err == nil {
		t.Fatal("Rollback returned nil on a deployment with no transactions")
	}
	if !strings.Contains(err.Error(), "100") {
		t.Errorf("the refusal does not say how many documents are left: %v", err)
	}
	if n != 100 {
		t.Errorf("the refusal named 100 documents but the collection holds %d", n)
	}
}

// There is no DDL on this engine, and the driver says so rather than
// swallowing a statement it cannot run.
func TestLiveExecRefusesDDL(t *testing.T) {
	ctx, d, _ := live(t)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	if err := tx.Exec(ctx, "CREATE TABLE users (id int)"); err == nil {
		t.Fatal("a DDL statement was accepted by an engine that has no DDL")
	} else if !strings.Contains(err.Error(), "no DDL") && !strings.Contains(err.Error(), "takes no DDL") {
		t.Errorf("the refusal does not say why: %v", err)
	}
}
