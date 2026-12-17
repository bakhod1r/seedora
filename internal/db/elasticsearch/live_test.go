// The Elasticsearch driver against a real cluster.
//
// It needs one, so it runs only when a DSN names it. Skip when unset, but Fatal
// rather than Skip once a DSN is given: somebody who sets it wants this run,
// and skipping on a bad connection is how a suite stays green without ever
// having executed.
//
//	make elastic-up
//	SEEDORA_TEST_ELASTICSEARCH='elasticsearch://127.0.0.1:19200' go test ./internal/db/elasticsearch/
package elasticsearch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/bakhod1r/seedora/internal/db"
	_ "github.com/bakhod1r/seedora/internal/db/elasticsearch"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
)

// The mapping is the catalog here: every field below was declared before a
// document arrived, which is what puts this engine with Cassandra rather than
// with MongoDB. `profile` is an object on purpose — its leaves become dotted
// column names, and nothing else in Seedora produces one.
const mapping = `{
  "mappings": {
    "properties": {
      "email":   {"type": "keyword"},
      "title":   {"type": "text"},
      "count":   {"type": "long"},
      "ratio":   {"type": "double"},
      "amount":  {"type": "scaled_float", "scaling_factor": 100},
      "live":    {"type": "boolean"},
      "created": {"type": "date"},
      "source":  {"type": "ip"},
      "profile": {"properties": {"city": {"type": "keyword"}}}
    }
  }
}`

const index = "seedora_test"

// rest talks to the cluster directly, for the fixtures and for the counts. What
// the tool believes it wrote is not evidence.
func rest(t *testing.T, method, path, body string) map[string]any {
	t.Helper()
	base := strings.Replace(os.Getenv("SEEDORA_TEST_ELASTICSEARCH"), "elasticsearch://", "http://", 1)
	base = strings.Replace(base, "es://", "http://", 1)

	var rdr io.Reader
	if body != "" {
		rdr = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, base+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("the cluster at the DSN in SEEDORA_TEST_ELASTICSEARCH did not answer: %v", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 400 && res.StatusCode != 404 {
		t.Fatalf("%s %s: %s: %s", method, path, res.Status, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func live(t *testing.T) (context.Context, db.Driver) {
	t.Helper()
	dsn := os.Getenv("SEEDORA_TEST_ELASTICSEARCH")
	if dsn == "" {
		t.Skip("set SEEDORA_TEST_ELASTICSEARCH to an Elasticsearch this test may destroy")
	}
	rest(t, "DELETE", "/"+index, "")
	rest(t, "PUT", "/"+index, mapping)

	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Elasticsearch is not reachable at the DSN in SEEDORA_TEST_ELASTICSEARCH: %v", err)
	}
	t.Cleanup(func() { d.Close(context.Background()) })
	return ctx, d
}

func indexTable(t *testing.T, ctx context.Context, d db.Driver) (*model.Schema, *model.Table) {
	t.Helper()
	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tb := s.Table(index)
	if tb == nil {
		t.Fatalf("introspection did not find the %s index", index)
	}
	return s, tb
}

// docsIn counts what is really in the index, after a refresh: documents written
// by _bulk are not searchable until one happens.
func docsIn(t *testing.T) int {
	t.Helper()
	rest(t, "POST", "/"+index+"/_refresh", "")
	body := rest(t, "GET", "/"+index+"/_count", "")
	n, _ := body["count"].(float64)
	return int(n)
}

// An index's mapping is a declared schema, and nothing here is inferred from
// the documents.
func TestLiveTheMappingIsTheCatalog(t *testing.T) {
	ctx, d := live(t)
	_, tb := indexTable(t, ctx, d)

	for _, name := range []string{"email", "title", "count", "ratio", "amount", "live", "created", "source"} {
		if tb.Column(name) == nil {
			t.Errorf("%s: missing from the mapping", name)
		}
	}
	// An object's leaves are addressed by a dotted path, which is what the
	// document has to carry for the value to land in the right field.
	if tb.Column("profile.city") == nil {
		t.Error("profile.city: an object's leaf did not become a column")
	}

	// Every field is optional here — a document missing one is indexed happily
	// — so there is no NOT NULL to report and none is invented.
	for _, c := range tb.Columns {
		if !c.Nullable {
			t.Errorf("%s: reported NOT NULL on an engine with no such thing", c.Name)
		}
	}
	// There are no keys above the field: the only id is the generated _id, and
	// reporting a primary key would be inventing one.
	if len(tb.PrimaryKey) != 0 {
		t.Errorf("a primary key was reported on an engine that has none: %v", tb.PrimaryKey)
	}
}

// Every field has to reach a generator, and the type names here are the
// cluster's own — `keyword` and `long` are not spellings any SQL engine uses.
func TestLiveEveryMappedFieldGetsAGenerator(t *testing.T) {
	ctx, d := live(t)
	s, tb := indexTable(t, ctx, d)

	p := plan.Infer(s)
	tp := p.Tables[index]
	if tp == nil {
		t.Fatal("the inferred plan has no entry for the index")
	}

	// Skip is the one that matters, not an empty Generator: an unrecognised
	// type gets the default generator *and* Skip, so the field is left out of
	// every document rather than filled badly. Checking the generator alone
	// passes while the documents come out missing half their fields.
	var skipped []string
	for _, c := range tb.Columns {
		cp := tp.Columns[c.Name]
		if cp == nil || cp.Generator == "" || cp.Skip {
			skipped = append(skipped, fmt.Sprintf("%s (%s)", c.Name, c.Native))
		}
	}
	if len(skipped) > 0 {
		t.Errorf("these fields would be left out of every document: %s", strings.Join(skipped, ", "))
	}
}

// The whole tool against this engine: infer a plan from the mapping, seed it,
// and count the documents in the cluster.
func TestLiveSeedRunFillsTheIndex(t *testing.T) {
	ctx, d := live(t)
	s, _ := indexTable(t, ctx, d)

	p := plan.Infer(s)
	p.Tables[index].Rows = 3000

	res, err := seed.Run(ctx, d, s, p, seed.Options{Truncate: true, Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 3000 {
		t.Errorf("the run reported %d documents, want 3000", res.Rows)
	}
	if got := docsIn(t); got != 3000 {
		t.Errorf("the index holds %d documents, want 3000", got)
	}

	// The mapping is strict about types — a string into a `long` is rejected
	// per document — so 3000 landing is itself evidence, and the fields are
	// checked directly rather than only counted.
	hit := rest(t, "GET", "/"+index+"/_search?size=1", "")
	hits, _ := hit["hits"].(map[string]any)
	list, _ := hits["hits"].([]any)
	if len(list) == 0 {
		t.Fatal("the index answered no documents")
	}
	doc, _ := list[0].(map[string]any)["_source"].(map[string]any)
	for _, field := range []string{"email", "count", "created"} {
		if _, ok := doc[field]; !ok {
			t.Errorf("a seeded document has no %s: %v", field, doc)
		}
	}
}

// Truncate is delete-by-query rather than dropping the index, because dropping
// it would take the mapping — the only schema this engine has — with it.
func TestLiveTruncateKeepsTheMapping(t *testing.T) {
	ctx, d := live(t)
	s, tb := indexTable(t, ctx, d)

	p := plan.Infer(s)
	p.Tables[index].Rows = 100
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

	if got := docsIn(t); got != 0 {
		t.Errorf("truncate left %d documents", got)
	}
	// The index is still there and still declares its fields.
	fresh, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again := fresh.Table(index); again == nil || again.Column("email") == nil {
		t.Error("the mapping did not survive the truncate")
	}
}

// _bulk is a batch and not an atomic unit, and the driver says so rather than
// returning nil. Nothing had ever checked that against a live cluster.
func TestLiveRollbackReportsWhatIsAlreadyPermanent(t *testing.T) {
	ctx, d := live(t)
	_, tb := indexTable(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := db.SliceSource{}
	for i := range 100 {
		rows = append(rows, map[string]any{"email": "a@b.c", "count": int64(i), "live": true})
	}
	if _, err := tx.Insert(ctx, tb, []string{"email", "count", "live"}, rows); err != nil {
		t.Fatal(err)
	}

	err = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("Rollback returned nil after indexing 100 documents")
	}
	for _, want := range []string{"cannot roll back", "already been applied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
	// The documents it refused to undo are really still there.
	if got := docsIn(t); got != 100 {
		t.Errorf("the refusal named 100 documents but the index holds %d", got)
	}

	empty, _ := d.Begin(ctx)
	if err := empty.Rollback(ctx); err != nil {
		t.Errorf("an empty rollback should be silent: %v", err)
	}
}

// A document the mapping rejects is reported rather than silently dropped: the
// bulk endpoint answers 200 whatever happens, and the failure is per item.
func TestLiveARejectedDocumentIsReported(t *testing.T) {
	ctx, d := live(t)
	_, tb := indexTable(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// `count` is a long; "not a number" cannot be coerced into one.
	rows := db.SliceSource{{"email": "a@b.c", "count": "not a number"}}
	if _, err := tx.Insert(ctx, tb, []string{"email", "count"}, rows); err == nil {
		t.Fatal("a document the mapping rejected was reported as indexed")
	} else if !strings.Contains(err.Error(), "bulk index") {
		t.Errorf("the failure does not say where it happened: %v", err)
	}
}
