set dotenv-load := true

db-new name:
    dbmate new {{name}}

db-up:
    dbmate up

db-down:
    dbmate down

api:
    go run ./cmd/api

worker:
    go run ./cmd/worker


build: build-api build-worker
    @echo building apps

build-api:
    @docker build --build-arg TARGET=cmd/api  -t files-uploader-api:dev .

build-worker:
    @docker build --build-arg TARGET=cmd/worker -t files-uploader-worker:dev .


# open the kind gateway at http://localhost:8080 (run once, survives restarts)
gateway-proxy node="kind-control-plane":
    @docker rm -f files-uploader-gateway >/dev/null 2>&1 || true
    docker run -d --name files-uploader-gateway --restart unless-stopped \
        --network kind -p 127.0.0.1:8080:8080 \
        alpine/socat:1.8.0.3 TCP-LISTEN:8080,fork,reuseaddr TCP:{{node}}:30081

# run all the tests
test:
    go test ./...
