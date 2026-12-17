# Seedora in a container.
#
# The engine set is chosen at build time, the same way the binary's is: linking
# every driver produces a 109 MB executable, most of it three cloud SDKs, so the
# default image carries the standard set and the others are built with
# --build-arg.
#
#   docker build -t seedora .
#   docker build --build-arg TAGS=warehouse -t seedora:warehouse .
#
# The UI binds to loopback by default, which inside a container means nothing
# outside it can reach the page. CMD therefore passes --host 0.0.0.0, and the
# origin guard's Host check relaxes with it — the container boundary is the
# thing keeping the page private, so publish the port only where that is true.
#
#   docker run --rm -p 7777:7777 -e SEEDORA_DSN=... seedora

# Pinned to the minor version go.mod requires: with GOTOOLCHAIN=local, which is
# what these images set, an older toolchain refuses the module outright rather
# than fetching a newer one.
FROM golang:1.26-alpine AS build

ARG TAGS=""
ARG VERSION="dev"
ARG COMMIT="none"

WORKDIR /src

# Dependencies first, so a change to the source does not re-download the module
# cache on every build.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# CGO stays off: the SQLite driver is pure Go, and turning it on would put a C
# toolchain in this image for nothing. The UI is embedded, so the binary is the
# whole artefact.
RUN CGO_ENABLED=0 go build -trimpath ${TAGS:+-tags "$TAGS"} \
      -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
      -o /seedora ./cmd/seedora

# Not scratch: the drivers dial TLS endpoints — a cloud warehouse, a managed
# Postgres — and without a CA bundle every one of those fails with an error
# about an unknown authority. Alpine is the smallest base that has one and a
# shell to debug with.
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata && \
    adduser -D -u 10001 seedora

COPY --from=build /seedora /usr/local/bin/seedora

# Nothing here needs root, and a seeding tool pointed at somebody's database is
# exactly the kind of thing to run without it.
USER seedora
WORKDIR /work

EXPOSE 7777
ENTRYPOINT ["seedora"]
CMD ["--host", "0.0.0.0"]
