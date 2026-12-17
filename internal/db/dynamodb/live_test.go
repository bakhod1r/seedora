// The DynamoDB driver against a real endpoint.
//
// It needs one, so it runs only when a DSN names it. Skip when unset, but Fatal
// rather than Skip once a DSN is given: somebody who sets it wants this run,
// and skipping on a bad connection is how a suite stays green without ever
// having executed.
//
//	make dynamo-up
//	SEEDORA_TEST_DYNAMODB='dynamodb://local:local@127.0.0.1:18000/?region=us-east-1' go test ./internal/db/dynamodb/
//
// The endpoint is the local emulator, which answers the same API. Pointing this
// at a real account would work and would bill for it, which is why nothing here
// creates a table it did not name.
package dynamodb_test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awsdynamo "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	awstypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/bakhod1r/seedora/internal/db"
	_ "github.com/bakhod1r/seedora/internal/db/dynamodb"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
)

const table = "seedora_test"

func live(t *testing.T) (context.Context, db.Driver) {
	t.Helper()
	dsn := os.Getenv("SEEDORA_TEST_DYNAMODB")
	if dsn == "" {
		t.Skip("set SEEDORA_TEST_DYNAMODB to a DynamoDB this test may destroy")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("DynamoDB is not reachable at the DSN in SEEDORA_TEST_DYNAMODB: %v", err)
	}
	t.Cleanup(func() { d.Close(context.Background()) })
	fixture(t, ctx, d)
	return ctx, d
}

// api is a plain AWS client built from the same DSN, for the control-plane
// calls Seedora deliberately has no path for.
func api(t *testing.T, ctx context.Context) *awsdynamo.Client {
	t.Helper()
	u, err := url.Parse(os.Getenv("SEEDORA_TEST_DYNAMODB"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(aws.CredentialsProviderFunc(
			func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: "local", SecretAccessKey: "local", Source: "test"}, nil
			})),
	)
	if err != nil {
		t.Fatal(err)
	}
	return awsdynamo.NewFromConfig(cfg, func(o *awsdynamo.Options) {
		o.BaseEndpoint = aws.String("http://" + u.Host)
	})
}

func dropTable(t *testing.T, ctx context.Context, _ db.Driver) {
	t.Helper()
	_, _ = api(t, ctx).DeleteTable(ctx, &awsdynamo.DeleteTableInput{TableName: aws.String(table)})
}

func createTable(t *testing.T, ctx context.Context, _ db.Driver) {
	t.Helper()
	client := api(t, ctx)
	_, err := client.CreateTable(ctx, &awsdynamo.CreateTableInput{
		TableName: aws.String(table),
		AttributeDefinitions: []awstypes.AttributeDefinition{
			{AttributeName: aws.String("tenant"), AttributeType: awstypes.ScalarAttributeTypeS},
			{AttributeName: aws.String("seq"), AttributeType: awstypes.ScalarAttributeTypeN},
		},
		KeySchema: []awstypes.KeySchemaElement{
			{AttributeName: aws.String("tenant"), KeyType: awstypes.KeyTypeHash},
			{AttributeName: aws.String("seq"), KeyType: awstypes.KeyTypeRange},
		},
		BillingMode: awstypes.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The emulator creates a table almost at once, but ACTIVE is the state the
	// data plane needs and it is not the state CreateTable returns.
	for range 60 {
		out, err := client.DescribeTable(ctx, &awsdynamo.DescribeTableInput{TableName: aws.String(table)})
		if err == nil && out.Table.TableStatus == awstypes.TableStatusActive {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("the table never became ACTIVE")
}

// fixture creates the table through the AWS API rather than through Seedora,
// which has no DDL for this engine — a table's key schema is the one thing
// DynamoDB declares, and it is declared with a control-plane call.
//
// The key is a compound one: a `string` partition key and a `number` sort key.
// The sort key is the half that matters here, because a number attribute
// refuses a string value, which is exactly what an unclassified type gets.
func fixture(t *testing.T, ctx context.Context, d db.Driver) {
	t.Helper()
	dropTable(t, ctx, d)
	createTable(t, ctx, d)
}

// A seeding run against this table fills the undeclared attributes too, so a
// few items are written first: everything beyond the key is inferred from
// stored items, and a table with none yields only its key.
func seedSamples(t *testing.T, ctx context.Context, d db.Driver, tb *model.Table) {
	t.Helper()
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := db.SliceSource{{
		"tenant": "acme", "seq": 1, "email": "a@b.c", "score": 1.5, "live": true,
	}}
	if _, err := tx.Insert(ctx, tb, []string{"tenant", "seq", "email", "score", "live"}, rows); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func schemaOf(t *testing.T, ctx context.Context, d db.Driver) (*model.Schema, *model.Table) {
	t.Helper()
	s, err := d.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tb := s.Table(table)
	if tb == nil {
		t.Fatalf("introspection did not find %s", table)
	}
	return s, tb
}

// The key schema is the one thing this engine declares, and it is as solid as a
// relational primary key. Everything else is inference from stored items.
func TestLiveTheKeySchemaIsDeclaredAndTheRestIsInferred(t *testing.T) {
	ctx, d := live(t)
	_, tb := schemaOf(t, ctx, d)
	seedSamples(t, ctx, d, tb)
	_, tb = schemaOf(t, ctx, d)

	if got := strings.Join(tb.PrimaryKey, ","); got != "tenant,seq" {
		t.Errorf("key read as [%s], want [tenant,seq] — HASH before RANGE", got)
	}
	for _, name := range []string{"tenant", "seq"} {
		c := tb.Column(name)
		if c == nil {
			t.Fatalf("%s: missing from the key schema", name)
		}
		// A key attribute is required on every item, which is the one NOT NULL
		// DynamoDB enforces.
		if c.Nullable {
			t.Errorf("%s: a key attribute read as nullable", name)
		}
		// A partition key paired with a sort key does not identify an item on
		// its own, so neither half is unique.
		if c.Unique {
			t.Errorf("%s: half of a compound key reported unique", name)
		}
	}

	// The sampled attributes come from the item written above, and every one of
	// them is nullable: an item omitting an attribute is perfectly valid.
	for _, name := range []string{"email", "score", "live"} {
		c := tb.Column(name)
		if c == nil {
			t.Errorf("%s: the sample did not find it", name)
			continue
		}
		if !c.Nullable {
			t.Errorf("%s: an undeclared attribute reported NOT NULL", name)
		}
	}
}

// The key attributes must reach a generator whose values the key type accepts.
// This is the failure that matters here: a `number` key filled with words is
// rejected by the service, so the run dies rather than producing bad data.
func TestLiveTheKeyAttributesGetGeneratorsTheKeyTypeAccepts(t *testing.T) {
	ctx, d := live(t)
	s, tb := schemaOf(t, ctx, d)

	p := plan.Infer(s)
	tp := p.Tables[table]
	if tp == nil {
		t.Fatal("the inferred plan has no entry for the table")
	}

	seq := tp.Columns["seq"]
	if seq == nil || seq.Skip {
		t.Fatal("seq is part of the key and cannot be skipped")
	}
	if seq.Generator != "int" && seq.Generator != "float" {
		t.Errorf("seq is a number attribute, yet the generator is %q — the service rejects that",
			seq.Generator)
	}
	if tenant := tp.Columns["tenant"]; tenant == nil || tenant.Skip {
		t.Error("tenant is part of the key and cannot be skipped")
	}
	_ = tb
}

// The whole tool against this engine: infer a plan, seed it, and read the items
// back through the API.
func TestLiveSeedRunWritesItems(t *testing.T) {
	ctx, d := live(t)
	s, tb := schemaOf(t, ctx, d)
	seedSamples(t, ctx, d, tb)
	s, tb = schemaOf(t, ctx, d)

	p := plan.Infer(s)
	p.Tables[table].Rows = 500

	res, err := seed.Run(ctx, d, s, p, seed.Options{Truncate: true, Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 500 {
		t.Errorf("the run reported %d items, want 500", res.Rows)
	}

	// ItemCount is refreshed about every six hours and is useless immediately
	// after a write, so the items are read rather than counted.
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := tx.ReadKeys(ctx, tb, "tenant", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) == 0 {
		t.Error("the table answered no items after a run that wrote 500")
	}
}

// Truncate scans for keys and deletes them in batches, because there is no
// operation that empties a table — dropping and recreating it would lose the
// key schema, the indexes, and the throughput settings.
func TestLiveTruncateEmptiesTheTable(t *testing.T) {
	ctx, d := live(t)
	s, tb := schemaOf(t, ctx, d)
	seedSamples(t, ctx, d, tb)

	p := plan.Infer(s)
	p.Tables[table].Rows = 200
	if _, err := seed.Run(ctx, d, s, p, seed.Options{Seed: 3}); err != nil {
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
	keys, err := after.ReadKeys(ctx, tb, "tenant", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Errorf("truncate left items behind: %v", keys)
	}

	// The table itself is still there, with its key schema intact.
	if _, again := schemaOf(t, ctx, d); len(again.PrimaryKey) != 2 {
		t.Error("the key schema did not survive the truncate")
	}
}

// BatchWriteItem is not atomic, and the driver says so rather than returning
// nil. Nothing had ever checked that against a live endpoint.
func TestLiveRollbackReportsWhatIsAlreadyPermanent(t *testing.T) {
	ctx, d := live(t)
	_, tb := schemaOf(t, ctx, d)

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := db.SliceSource{}
	for i := range 50 {
		rows = append(rows, map[string]any{"tenant": "acme", "seq": i, "email": "a@b.c"})
	}
	if _, err := tx.Insert(ctx, tb, []string{"tenant", "seq", "email"}, rows); err != nil {
		t.Fatal(err)
	}

	err = tx.Rollback(ctx)
	if err == nil {
		t.Fatal("Rollback returned nil after writing 50 items")
	}
	for _, want := range []string{"cannot roll back", "already been applied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
	// The items it refused to undo are really still there.
	after, _ := d.Begin(ctx)
	keys, err := after.ReadKeys(ctx, tb, "tenant", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) == 0 {
		t.Error("the refusal named 50 items but the table answered none")
	}

	empty, _ := d.Begin(ctx)
	if err := empty.Rollback(ctx); err != nil {
		t.Errorf("an empty rollback should be silent: %v", err)
	}
}

// There is no DDL here — a table is created with a control-plane call — and the
// driver says so rather than swallowing a statement.
func TestLiveExecRefusesDDL(t *testing.T) {
	ctx, d := live(t)
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	if err := tx.Exec(ctx, "CREATE TABLE x (id int)"); err == nil {
		t.Fatal("a DDL statement was accepted by an engine that has none")
	}
}
