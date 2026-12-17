BINARY  := seedora
PKG     := ./cmd/seedora
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS := -s -w \
	-X main.version=$(VERSION) \
	-X main.commit=$(COMMIT) \
	-X main.date=$(DATE)

.PHONY: help build dev dev-big dev-mysql test test-js test-browser test-all race cover vet fmt lint bench pages clean demo demo-big mysql-up mysql-down pg-up pg-down mssql-up mssql-down clickhouse-up clickhouse-down trino-up trino-down mongo-up mongo-down mongo-rs-up mongo-rs-down cassandra-up cassandra-down elastic-up elastic-down neo4j-up neo4j-down dynamo-up dynamo-down redis-up redis-down firebird-up firebird-down oracle-up oracle-down

help:
	@echo "build   single binary with the UI embedded"
	@echo "dev     run against the demo database, UI on :7777"
	@echo "dev-big run against the large demo schema, UI on :7777"
	@echo "mysql-up start a throwaway MySQL in Docker, on :13306"
	@echo "dev-mysql run against that MySQL, seeding the example schema's migrations"
	@echo "mysql-down remove it"
	@echo "test    unit tests"
	@echo "test-js the page's router and layout, under node"
	@echo "test-browser the page in a real browser (needs Playwright, see tests/browser)"
	@echo "test-all everything above, plus the integration tests against the throwaway servers"
	@echo "pg-up   start a throwaway PostgreSQL in Docker, on :15432"
	@echo "pg-down remove it"
	@echo "mssql-up start a throwaway SQL Server in Docker, on :11433"
	@echo "mssql-down remove it"
	@echo "clickhouse-up start a throwaway ClickHouse in Docker, on :19000"
	@echo "clickhouse-down remove it"
	@echo "trino-up start a throwaway Trino in Docker, on :18080"
	@echo "trino-down remove it"
	@echo "mongo-up start a standalone MongoDB in Docker, on :27018 (no transactions)"
	@echo "mongo-rs-up start a single-node replica set, on :27019 (transactions)"
	@echo "mongo-down / mongo-rs-down remove them"
	@echo "cassandra-up start a throwaway Cassandra in Docker, on :19042"
	@echo "cassandra-down remove it"
	@echo "elastic-up start a throwaway Elasticsearch in Docker, on :19200"
	@echo "elastic-down remove it"
	@echo "neo4j-up start a throwaway Neo4j in Docker, on :17687"
	@echo "neo4j-down remove it"
	@echo "dynamo-up start the DynamoDB emulator in Docker, on :18000"
	@echo "redis-up start a throwaway Redis in Docker, on :16379"
	@echo "dynamo-down / redis-down remove them"
	@echo "firebird-up start a throwaway Firebird in Docker, on :13050"
	@echo "firebird-down remove it"
	@echo "oracle-up start a throwaway Oracle Free in Docker, on :11521"
	@echo "oracle-down remove it"
	@echo "race    unit tests under the race detector"
	@echo "cover   tests with a coverage report"
	@echo "bench   generation and insert throughput"
	@echo "pages   build the static demo published to GitHub Pages"
	@echo "vet     go vet"
	@echo "fmt     gofmt every file"
	@echo "demo    build a throwaway SQLite database to point Seedora at"
	@echo "demo-big build the large demo database"

# The UI is embedded with go:embed, so there is no asset pipeline and no
# separate build step — one command produces the shippable artefact.
build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) $(PKG)

dev: demo
	go run $(PKG) --dsn ./tmp/demo.db --config ./tmp/demo.yaml

dev-big: demo-big
	go run $(PKG) --dsn ./tmp/demo20.db --config ./tmp/demo20.yaml

test:
	go test ./...

# The diagram is the largest part of the codebase and its geometry is plain
# functions, so it is tested the same way everything else is. node's own test
# runner, no dependencies, no package.json: the point of this project is not
# having a JavaScript toolchain.
test-js:
	node --test tests/ui/*.test.mjs

# The page in a real Chromium: the layout as the browser computes it, the drag
# gestures, and a seeding run driven from the UI. This is the only target with
# a dependency list, and it is deliberately outside the build — see
# tests/browser/requirements.txt. PYTHON points at the interpreter holding
# them.
PYTHON ?= .venv/bin/python

test-browser:
	@test -x "$(PYTHON)" || { \
		echo "no interpreter at $(PYTHON) — see tests/browser/requirements.txt,"; \
		echo "or pass one: make test-browser PYTHON=/path/to/python"; exit 1; }
	$(PYTHON) -m pytest tests/browser/ -q

# Everything, including the integration tests that skip without a server. Every
# container has to be up; `make pg-up mysql-up mssql-up` first.
#
# A DSN that is set but cannot be reached is a failure, not a skip, so this
# target is all or nothing on purpose.
test-all: test-js
	SEEDORA_TEST_POSTGRES=postgres://seedora:seedora@127.0.0.1:15432/seedora_test?sslmode=disable \
	SEEDORA_TEST_MYSQL=mysql://root:seedora@127.0.0.1:13306/seedora_dev \
	SEEDORA_TEST_SQLSERVER='sqlserver://sa:Seedora!Passw0rd@127.0.0.1:11433?database=master' \
	SEEDORA_TEST_CLICKHOUSE='clickhouse://default:seedora@127.0.0.1:19000/seedora_test' \
	SEEDORA_TEST_TRINO='trino://test@127.0.0.1:18080?catalog=memory&schema=seedora_test' \
	SEEDORA_TEST_MONGODB='mongodb://127.0.0.1:27018/seedora_test' \
	SEEDORA_TEST_CASSANDRA='cassandra://127.0.0.1:19042/seedora_test' \
	SEEDORA_TEST_ELASTICSEARCH='elasticsearch://127.0.0.1:19200' \
	SEEDORA_TEST_NEO4J='neo4j://neo4j:seedora-test@127.0.0.1:17687' \
	SEEDORA_TEST_DYNAMODB='dynamodb://local:local@127.0.0.1:18000/?region=us-east-1' \
	SEEDORA_TEST_REDIS='redis://127.0.0.1:16379/0' \
	SEEDORA_TEST_FIREBIRD='firebird://SYSDBA:seedora@127.0.0.1:13050//var/lib/firebird/data/seedora_test.fdb' \
	SEEDORA_TEST_ORACLE='oracle://seedora:seedora@127.0.0.1:11521/FREEPDB1' \
	go test ./...

# The Postgres counterpart to mysql-up. The integration tests in tests/ skip
# without SEEDORA_TEST_POSTGRES, which on a laptop means they are usually not
# run at all; this is the one line that fixes that.
pg-up:
	docker run -d --name seedora-postgres \
		-e POSTGRES_PASSWORD=seedora -e POSTGRES_USER=seedora -e POSTGRES_DB=seedora_test \
		-p 15432:5432 postgres:16-alpine
	@echo "waiting for PostgreSQL…"
	@until docker exec seedora-postgres pg_isready -U seedora -q 2>/dev/null; do sleep 1; done
	@echo "postgres://seedora:seedora@127.0.0.1:15432/seedora_test?sslmode=disable"

pg-down:
	docker rm -f seedora-postgres

# A throwaway SQL Server. The image is amd64 only, so on an Apple Silicon
# machine this runs under emulation — slower to start, which is what the long
# wait below is for. The password has to satisfy the server's own policy or the
# container exits on boot without saying why.
mssql-up:
	docker run -d --name seedora-mssql --platform linux/amd64 \
		-e ACCEPT_EULA=Y -e 'MSSQL_SA_PASSWORD=Seedora!Passw0rd' -e MSSQL_PID=Developer \
		-p 11433:1433 mcr.microsoft.com/mssql/server:2022-latest
	@echo "waiting for SQL Server…"
	@until docker exec seedora-mssql /opt/mssql-tools18/bin/sqlcmd -C -S localhost \
		-U sa -P 'Seedora!Passw0rd' -Q "SELECT 1" >/dev/null 2>&1; do sleep 2; done
	@echo "sqlserver://sa:Seedora!Passw0rd@127.0.0.1:11433?database=master"

mssql-down:
	docker rm -f seedora-mssql

# A throwaway ClickHouse. The native protocol is on 9000; 8123 is the HTTP
# interface, which Seedora does not speak but which is what a browser or curl
# can reach the server on while debugging.
clickhouse-up:
	docker run -d --name seedora-clickhouse \
		-e CLICKHOUSE_PASSWORD=seedora -e CLICKHOUSE_DB=seedora_test \
		-p 18123:8123 -p 19000:9000 clickhouse/clickhouse-server:24.8-alpine
	@echo "waiting for ClickHouse…"
	@until docker exec seedora-clickhouse clickhouse-client --password seedora -q "SELECT 1" >/dev/null 2>&1; do sleep 1; done
	@echo "clickhouse://default:seedora@127.0.0.1:19000/seedora_test"

clickhouse-down:
	docker rm -f seedora-clickhouse

# A throwaway Trino. The stock image carries no connector that accepts a write,
# so a memory catalog is written into it: what a Trino statement may do is the
# connector's answer, not Trino's, and a coordinator with nothing writable
# behind it cannot test a seeding tool at all.
trino-up:
	@mkdir -p tmp/trino
	@printf 'connector.name=memory\n' > tmp/trino/memory.properties
	docker run -d --name seedora-trino -p 18080:8080 trinodb/trino:483
	@echo "waiting for Trino…"
	@until docker exec seedora-trino trino --execute "SELECT 1" >/dev/null 2>&1; do sleep 2; done
	# The catalog is copied in and the server restarted, rather than bind
	# mounted: a mount needs the directory to be shared with the Docker VM,
	# which is a per-machine setting this cannot assume.
	docker cp tmp/trino/memory.properties seedora-trino:/etc/trino/catalog/memory.properties
	docker restart seedora-trino
	@until docker exec seedora-trino trino --execute "SELECT 1" >/dev/null 2>&1; do sleep 2; done
	@docker exec seedora-trino trino --execute "CREATE SCHEMA IF NOT EXISTS memory.seedora_test" >/dev/null
	@echo "trino://test@127.0.0.1:18080?catalog=memory&schema=seedora_test"

trino-down:
	docker rm -f seedora-trino

# Two MongoDBs, because the driver behaves differently on each and both are
# real deployments. A standalone has no oplog and so no transactions, which is
# what most local development runs; a replica set has them, and there a
# rollback really unwinds. The tests read which one they are talking to and
# assert the behaviour that is correct for it.
mongo-up:
	docker run -d --name seedora-mongo -p 27018:27017 mongo:7
	@echo "waiting for MongoDB…"
	@until docker exec seedora-mongo mongosh --quiet --eval "db.adminCommand({ping:1}).ok" >/dev/null 2>&1; do sleep 1; done
	@echo "mongodb://127.0.0.1:27018/seedora_test"

mongo-down:
	docker rm -f seedora-mongo

mongo-rs-up:
	docker run -d --name seedora-mongo-rs -p 27019:27017 mongo:7 --replSet rs0 --bind_ip_all
	@echo "waiting for MongoDB…"
	@until docker exec seedora-mongo-rs mongosh --quiet --eval "db.adminCommand({ping:1}).ok" >/dev/null 2>&1; do sleep 1; done
	@docker exec seedora-mongo-rs mongosh --quiet --eval \
		"rs.initiate({_id:'rs0',members:[{_id:0,host:'127.0.0.1:27017'}]})" >/dev/null 2>&1 || true
	@echo "waiting for the set to elect itself…"
	@until docker exec seedora-mongo-rs mongosh --quiet --eval "db.hello().isWritablePrimary" 2>/dev/null | grep -q true; do sleep 1; done
	@echo "mongodb://127.0.0.1:27019/seedora_test?directConnection=true"

mongo-rs-down:
	docker rm -f seedora-mongo-rs

# A throwaway Cassandra. It is the slowest of these to start — a minute is
# normal — and the keyspace has to exist before a DSN can name one, since a
# keyspace is what a schema means here.
cassandra-up:
	docker run -d --name seedora-cassandra -p 19042:9042 \
		-e CASSANDRA_CLUSTER_NAME=seedora -e HEAP_NEWSIZE=128M -e MAX_HEAP_SIZE=1G \
		cassandra:5
	@echo "waiting for Cassandra…"
	@until docker exec seedora-cassandra cqlsh -e "SELECT release_version FROM system.local" >/dev/null 2>&1; do sleep 5; done
	@docker exec seedora-cassandra cqlsh -e \
		"CREATE KEYSPACE IF NOT EXISTS seedora_test WITH replication = {'class':'SimpleStrategy','replication_factor':1}" >/dev/null
	@echo "cassandra://127.0.0.1:19042/seedora_test"

cassandra-down:
	docker rm -f seedora-cassandra

# A throwaway Elasticsearch. Security is off because a token exchange has
# nothing to do with what these tests exercise, and the heap is capped so the
# container does not take a third of the machine.
elastic-up:
	docker run -d --name seedora-es -p 19200:9200 \
		-e discovery.type=single-node -e xpack.security.enabled=false \
		-e ES_JAVA_OPTS="-Xms512m -Xmx1g" \
		docker.elastic.co/elasticsearch/elasticsearch:8.15.0
	@echo "waiting for Elasticsearch…"
	@until curl -sf http://127.0.0.1:19200/_cluster/health >/dev/null 2>&1; do sleep 2; done
	@echo "elasticsearch://127.0.0.1:19200"

elastic-down:
	docker rm -f seedora-es

# A throwaway Neo4j. The password is set through the image's own variable
# because the server refuses to start with the default one still in place, and
# the heap is capped so the container does not take a third of the machine.
neo4j-up:
	docker run -d --name seedora-neo4j -p 17687:7687 -p 17474:7474 \
		-e NEO4J_AUTH=neo4j/seedora-test \
		-e NEO4J_server_memory_heap_max__size=512m \
		neo4j:5
	@echo "waiting for Neo4j…"
	@until docker exec seedora-neo4j cypher-shell -u neo4j -p seedora-test "RETURN 1" >/dev/null 2>&1; do sleep 2; done
	@echo "neo4j://neo4j:seedora-test@127.0.0.1:17687"

neo4j-down:
	docker rm -f seedora-neo4j

# The DynamoDB emulator. It answers the same API as the service, which is what
# makes the driver testable at all: the real thing needs an account and bills
# per request.
dynamo-up:
	docker run -d --name seedora-dynamo -p 18000:8000 amazon/dynamodb-local:latest
	@echo "waiting for DynamoDB…"
	@until curl -s -o /dev/null http://127.0.0.1:18000; do sleep 1; done
	@echo "dynamodb://local:local@127.0.0.1:18000/?region=us-east-1"

dynamo-down:
	docker rm -f seedora-dynamo

# A throwaway Redis. Database 0 of it is one these tests flush.
redis-up:
	docker run -d --name seedora-redis -p 16379:6379 redis:7-alpine
	@echo "waiting for Redis…"
	@until docker exec seedora-redis redis-cli PING >/dev/null 2>&1; do sleep 1; done
	@echo "redis://127.0.0.1:16379/0"

redis-down:
	docker rm -f seedora-redis

# A throwaway Firebird. The database is a file inside the container and the DSN
# carries its path, which is why the URL below has two slashes: one ends the
# host, and the other starts an absolute path.
firebird-up:
	docker run -d --name seedora-firebird -p 13050:3050 \
		-e FIREBIRD_ROOT_PASSWORD=seedora -e FIREBIRD_DATABASE=seedora_test.fdb \
		firebirdsql/firebird:5
	@echo "waiting for Firebird…"
	@until docker logs seedora-firebird 2>&1 | grep -q "Starting Firebird"; do sleep 1; done
	@echo "firebird://SYSDBA:seedora@127.0.0.1:13050//var/lib/firebird/data/seedora_test.fdb"

firebird-down:
	docker rm -f seedora-firebird

# A throwaway Oracle Free. The image creates an application user and a pluggable
# database for it, which is what the DSN names — connecting as SYSDBA would put
# the test tables in the container's own schema.
oracle-up:
	docker run -d --name seedora-oracle -p 11521:1521 \
		-e ORACLE_PASSWORD=seedora -e APP_USER=seedora -e APP_USER_PASSWORD=seedora \
		gvenzl/oracle-free:23-slim
	@echo "waiting for Oracle…"
	@until docker logs seedora-oracle 2>&1 | grep -q "DATABASE IS READY TO USE"; do sleep 5; done
	@echo "oracle://seedora:seedora@127.0.0.1:11521/FREEPDB1"

oracle-down:
	docker rm -f seedora-oracle

# A throwaway MySQL to develop and test the driver against. The port is not
# 3306, so it cannot collide with one already running on the machine.
mysql-up:
	docker run -d --name seedora-mysql \
		-e MYSQL_ROOT_PASSWORD=seedora -e MYSQL_DATABASE=seedora_dev \
		-p 13306:3306 mysql:8
	@echo "waiting for MySQL…"
	@until docker exec seedora-mysql mysqladmin ping -h 127.0.0.1 -pseedora --silent 2>/dev/null; do sleep 1; done
	@echo "mysql://root:seedora@127.0.0.1:13306/seedora_dev"

mysql-down:
	docker rm -f seedora-mysql

# The migrations flag is the point of this target: an empty database and a
# directory of .sql files is the state a fresh checkout is in.
dev-mysql:
	go run $(PKG) --dsn mysql://root:seedora@127.0.0.1:13306/seedora_dev \
		--migrations ./examples/mysql-migrations/migrations \
		--config ./examples/mysql-migrations/seedora.yaml

# Generation runs on a worker pool, so the race detector is not optional here.
race:
	go test -race ./...

# The Pages demo is generated, never hand-maintained: it copies the UI's own
# files and records the API's answers by running the tool against the example
# schema, so it cannot drift from the product.
pages:
	go run ./tools/pages
	@echo "docs/ ready — serve it with: python3 -m http.server -d docs 8080"

# Benchmarks live outside internal/ so `go test ./...` stays fast; they are run
# on purpose or not at all.
bench:
	go test ./benchmarks/ -bench . -benchtime 3s -run XXX

cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

vet:
	go vet ./...

fmt:
	gofmt -l -w .

lint: fmt vet race test-js

clean:
	go clean
	rm -rf $(BINARY) coverage.out tmp

# demo builds a small schema worth seeding: a foreign key, a unique column with
# a length limit, and a nullable one, which is enough to exercise every path.
demo:
	@mkdir -p tmp
	@test -f tmp/demo.db || sqlite3 tmp/demo.db "\
CREATE TABLE users ( \
  id INTEGER PRIMARY KEY, \
  email VARCHAR(60) NOT NULL UNIQUE, \
  first_name VARCHAR(50) NOT NULL, \
  last_name VARCHAR(50) NOT NULL, \
  city VARCHAR(60), \
  phone VARCHAR(30), \
  company VARCHAR(80), \
  is_active BOOLEAN NOT NULL, \
  created_at TIMESTAMP NOT NULL); \
CREATE TABLE orders ( \
  id INTEGER PRIMARY KEY, \
  user_id INTEGER NOT NULL REFERENCES users(id), \
  status VARCHAR(20) NOT NULL, \
  total DECIMAL(10,2) NOT NULL, \
  placed_at TIMESTAMP NOT NULL);"
	@echo "tmp/demo.db ready"

# demo-big is the same idea at the size a real schema reaches. Two tables prove
# the seeder runs; they prove nothing about the layout, the edge routing, or the
# colour scheme. It also carries all four cardinalities, which are each drawn
# differently and so are each a way to get the diagram wrong.
demo-big:
	@mkdir -p tmp
	@test -f tmp/demo20.db || sqlite3 tmp/demo20.db < testdata/demo_large.sql
	@echo "tmp/demo20.db ready"
