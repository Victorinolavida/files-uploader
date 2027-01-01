# syntax=docker/dockerfile:1

FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG TARGET
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /out/app ./${TARGET}

# One-off image: applies the migrations to DATABASE_URL.
FROM amacneil/dbmate:2.36.0 AS migrate
COPY db/migrations /db/migrations
ENTRYPOINT ["dbmate", "--no-dump-schema", "-d", "/db/migrations"]
CMD ["up"]

# Last, so it is the one built without --target.
FROM alpine:3.20 AS app
WORKDIR /app
COPY --from=build /out/app /app/app
COPY views ./views
COPY db/migrations ./db/migrations
ENTRYPOINT ["/app/app"]
