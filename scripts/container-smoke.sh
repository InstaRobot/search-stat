#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d /tmp/search-stat-smoke.XXXXXXXX)
tag="search-stat:smoke-${work##*.}"
cid=
cleanup() {
    set +e
    if [ -n "$cid" ]; then docker rm -f "$cid" >/dev/null; fi
    if [ -f "$work/id" ]; then docker image rm "$tag" >/dev/null; fi
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

docker build --iidfile "$work/id" -t "$tag" .
image=$(cat "$work/id")
# Scratch must contain only the CA bundle and executable, with no hidden earlier layers.
docker image save -o "$work/image.tar" "$image"
python3 - "$work/image.tar" <<'PYTHON'
import json, sys, tarfile

with tarfile.open(sys.argv[1]) as archive:
    manifest, = json.load(archive.extractfile("manifest.json"))
    config = json.load(archive.extractfile(manifest["Config"]))["config"]
    if (config.get("User") != "65532:65532" or config.get("Labels")
            or config.get("Entrypoint") != ["/search-stat"] or config.get("Cmd")
            or (config.get("Env") or []) not in ([], [
                "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"])):
        sys.exit("Unexpected runtime user or image configuration")
    files = []
    for path in manifest["Layers"]:
        with tarfile.open(fileobj=archive.extractfile(path), mode="r|*") as layer:
            files.extend(item.name for item in layer if not item.isdir())
    if sorted(files) != ["etc/ssl/certs/ca-certificates.crt", "search-stat"]:
        sys.exit("Unexpected files in runtime layers")
PYTHON

start() {
    mkdir "$work/$1"
    cat > "$work/$1/config.json" <<JSON
{"listen":"0.0.0.0:8080","allowed_origins":[],
 "agents":[{"id":"$1","key_file":"key"}],
 "wordstat":{"enabled":false},"google_trends_rss":{"enabled":false,"markets":["RU","RS"]}}
JSON
    if [ -n "$2" ]; then printf '%s\n' "$2" > "$work/$1/key"; fi
    chmod 755 "$work/$1"
    chmod 444 "$work/$1"/*
    cid=$(docker run -d -p 127.0.0.1::8080 \
        -v "$work/$1:/run/search-stat:ro" -e SEARCH_STAT_CONFIG=/run/search-stat/config.json "$image")
}

request() {
    expected=$1
    shift
    status=$(curl --noproxy '*' -sS --max-time 5 -o "$work/body" -w '%{http_code}' \
        -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
        -H 'MCP-Protocol-Version: 2025-11-25' "$@" \
        -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}' "$url/mcp")
    if [ "$status" != "$expected" ]; then
        echo "Expected MCP HTTP $expected, got $status" >&2
        exit 1
    fi
}

check_client() {
    start "$1" "$2"
    check_access "$1" "$2" "$3"
}

check_access() {
    url="http://$(docker port "$cid" 8080/tcp)"
    curl --noproxy '*' -fsS --retry 5 --retry-all-errors --retry-delay 1 --max-time 3 "$url/ready" | grep -qx ready
    curl --noproxy '*' -fsS --max-time 3 "$url/live" | grep -qx live
    docker exec "$cid" /search-stat healthcheck
    request 401
    request 401 -H "Authorization: Bearer $3"
    request 200 -H "Authorization: Bearer $2"
    grep -q '"tools":\[' "$work/body"
    docker rm -f "$cid" >/dev/null
    cid=
    echo "$1: health and MCP access passed"
}

check_client author smoke-author smoke-editor
check_client editor smoke-editor smoke-author
cid=$(docker run -d --read-only -p 127.0.0.1::8080 \
    -e MCP_AUTH_TOKEN=smoke-env -e GOOGLE_TRENDS_ENABLED=true -e MARKETS=RU,RS \
    -e YANDEX_API_KEY=smoke-provider "$image")
check_access environment smoke-env smoke-provider

start missing ''
for attempt in 1 2 3 4 5; do
    [ "$(docker inspect -f '{{.State.Status}}' "$cid")" = exited ] && break
    sleep 1
done
[ "$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' "$cid")" = "exited 1" ]
[ "$(docker logs "$cid" 2>&1)" = '{"field":"agents.key_file","status":"invalid_config"}' ]
echo "Missing key rejected"
