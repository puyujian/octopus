#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
repo=$PWD
module=github.com/QuantumNous/new-api/relaykit
service=octopus
health_url=${OCTOPUS_HEALTH_URL:-http://127.0.0.1:8280}
binary_path=build/docker/linux/arm64/octopus
state_file=build/relaykit-deployed
mkdir -p build "$(dirname "$binary_path")"
exec 9>build/relaykit-update.lock
flock 9

curl_github_args=(
    --fail --silent --show-error --location --retry 2 --max-time 30
)
if [[ -n ${GITHUB_TOKEN:-} ]]; then
    curl_github_args+=(-H "Authorization: Bearer ${GITHUB_TOKEN}")
fi

revision=$(
    curl "${curl_github_args[@]}" \
        'https://api.github.com/repos/QuantumNous/new-api/commits?sha=main&path=relaykit&per_page=1' |
        python3 -c 'import json, sys; print(json.load(sys.stdin)[0]["sha"])'
)
current_image=$(docker inspect --format '{{.Image}}' "$service")
if [[ ${1:-} != --deploy && -f $state_file ]] &&
    [[ $(cat "$state_file") == "$revision $current_image" ]] &&
    [[ $(docker inspect --format '{{.State.Running}}' "$service") == true ]]; then
    printf 'RelayKit %s already deployed\n' "$revision"
    exit 0
fi

candidate=$(mktemp -d build/relaykit.XXXXXX)
container_candidate=/src/$candidate
rollback_needed=false
switch_started=false
modules_changed=false
finish() {
    local status=$?
    if $rollback_needed && ! rollback; then
        printf 'Rollback failed. Previous deployment files are in %s\n' "$candidate" >&2
        exit 1
    fi
    rm -rf -- "$candidate"
    exit "$status"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

go_in_container() {
    docker run --rm \
        -v "$repo:/src" \
        -v octopus-go-mod-cache:/go/pkg/mod \
        -v octopus-go-build-cache:/root/.cache/go-build \
        -e CGO_ENABLED=0 -e GOOS=linux -e GOARCH=arm64 \
        -w /src golang:1.26 go "$@"
}

cp go.mod go.sum "$candidate/"
cp go.mod "$candidate/original.mod"
cp go.sum "$candidate/original.sum"
modfile="-modfile=$container_candidate/go.mod"
go_in_container get "$modfile" "$module@$revision"
go_in_container mod tidy "$modfile"
version=$(go_in_container list "$modfile" -m -f '{{.Version}}' "$module")
printf 'Testing RelayKit %s (%s)\n' "$version" "$revision"
go_in_container test "$modfile" -mod=readonly -tags=jsoniter -count=1 ./...

commit=$(git -c "safe.directory=$repo" rev-parse --short HEAD)
release=$(git -c "safe.directory=$repo" describe --tags --abbrev=0 2>/dev/null || echo dev)
build_time=$(TZ=Asia/Shanghai date '+%FT%T%z')
go_in_container build "$modfile" -mod=readonly -buildvcs=false -tags=jsoniter \
    -ldflags="-s -w -X github.com/bestruirui/octopus/internal/conf.Version=$release -X github.com/bestruirui/octopus/internal/conf.Commit=$commit -X github.com/bestruirui/octopus/internal/conf.BuildTime=$build_time -X github.com/bestruirui/octopus/internal/conf.Author=hureru" \
    -o "$container_candidate/octopus" ./

if ! cmp -s go.mod "$candidate/original.mod" || ! cmp -s go.sum "$candidate/original.sum"; then
    echo 'go.mod or go.sum changed during the build' >&2
    exit 1
fi

health() {
    local attempt health_status
    for attempt in {1..45}; do
        health_status=$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$service" 2>/dev/null || echo unknown)
        if curl --silent --fail --max-time 2 --output /dev/null "$health_url/" &&
            curl --silent --fail --max-time 2 --output /dev/null "$health_url/manifest.json" &&
            [[ $(docker inspect --format '{{.State.Status}} {{.RestartCount}}' "$service") == 'running 0' ]] &&
            [[ $health_status == 'healthy' || $health_status == 'none' ]]; then
            return 0
        fi
        sleep 1
    done
    return 1
}

if [[ -f $binary_path ]]; then
    cp -p "$binary_path" "$candidate/previous-octopus"
fi
previous_tag=$(docker inspect --format '{{.Config.Image}}' "$service")

# Roll rollback tags before rebuilding the local image so two prior healthy images stay tagged.
if docker image inspect octopus:rollback-1 >/dev/null 2>&1; then
    prev_rb1=$(docker image inspect --format '{{.Id}}' octopus:rollback-1 2>/dev/null || true)
    if [[ -n $prev_rb1 && $prev_rb1 != "$current_image" ]]; then
        docker image tag "$prev_rb1" octopus:rollback-2 || true
    fi
fi
docker image tag "$current_image" octopus:rollback-1 || true

rollback() {
    if [[ -f $candidate/previous-octopus ]]; then
        cp -p "$candidate/previous-octopus" "$binary_path" || return 1
    else
        rm -f "$binary_path" || return 1
    fi
    if $modules_changed; then
        cp "$candidate/original.mod" go.mod || return 1
        cp "$candidate/original.sum" go.sum || return 1
    fi
    docker image tag "$current_image" "$previous_tag" || return 1
    if $switch_started; then
        docker compose up -d --no-build --force-recreate "$service" || return 1
        health || return 1
    fi
}

rollback_needed=true
mv -f "$candidate/octopus" "$binary_path"
docker compose build "$service"
switch_started=true
if ! docker compose up -d --no-build --force-recreate "$service" || ! health; then
    echo "Octopus failed to start with RelayKit $version. Restoring the previous image." >&2
    exit 1
fi

modules_changed=true
mv -f "$candidate/go.mod" go.mod
mv -f "$candidate/go.sum" go.sum
printf '%s %s\n' "$revision" "$(docker inspect --format '{{.Image}}' "$service")" > "$candidate/deployed"
mv -f "$candidate/deployed" "$state_file"
rollback_needed=false
docker image prune -f >/dev/null 2>&1 || true
printf 'Deployed RelayKit %s (%s)\n' "$version" "$revision"
