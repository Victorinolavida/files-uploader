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

FROM alpine:3.20
WORKDIR /app
COPY --from=build /out/app /app/app
COPY views ./views
COPY db/migrations ./db/migrations
ENTRYPOINT ["/app/app"]
