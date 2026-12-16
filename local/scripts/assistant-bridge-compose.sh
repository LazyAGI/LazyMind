#!/bin/sh
set -eu

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum
    else
        shasum -a 256
    fi
}

case "${1-}" in
    publish|start|stop|status|connect) action=$1 ;;
    *) fail 'Usage: assistant-bridge-compose.sh <publish|start|stop|status|connect> [Compose options]' ;;
esac
shift

# Let Compose resolve -p, COMPOSE_PROJECT_NAME, and the project configuration
# using the same options as make up/down. Neither of these lookups needs the
# daemon, so status and stop work even after Docker has been shut down.
project=$(docker compose "$@" config --environment | sed -n 's/^COMPOSE_PROJECT_NAME=//p')
case "$project" in
    ''|*[!a-z0-9_-]*) fail 'Unable to resolve the Docker Compose project name.' ;;
esac
if [ -n "${DOCKER_HOST:-}" ] && [ -z "${DOCKER_CONTEXT:-}" ]; then
    context=host
    engine=$DOCKER_HOST
else
    context=$(docker context show) || fail 'Unable to resolve the Docker context.'
    [ -n "$context" ] || fail 'The Docker context is empty.'
    engine=$(docker context inspect "$context" --format '{{.Endpoints.docker.Host}}') ||
        fail 'Unable to resolve the Docker context endpoint.'
fi
[ -n "$engine" ] && [ "$engine" != '<no value>' ] || fail 'The Docker context endpoint is empty.'
digest=$(printf '%s\0%s\0%s' "$project" "$context" "$engine" | sha256)
LAZYMIND_ASSISTANT_DEPLOYMENT_ID=compose-${digest%% *}
LAZYMIND_RUNTIME_PROFILE=compose-bridge
LAZYMIND_ASSISTANT_ORIGIN=
LAZYMIND_ASSISTANT_DEPLOYMENT=compose

if [ "$action" = publish ] || [ "$action" = start ] || [ "$action" = connect ]; then
    mapping=$(docker compose "$@" port frontend 80) ||
        fail 'Start the selected Docker Compose frontend before using its Assistant Bridge.'
    port=$(printf '%s\n' "$mapping" | sed -n '1s/.*://p')
    case "$port" in
        ''|*[!0-9]*) fail 'Unable to resolve the selected Compose frontend port.' ;;
    esac
    LAZYMIND_FRONTEND_PORT=$port
    LAZYMIND_ASSISTANT_ORIGIN="http://localhost:$port"
    marker=$(printf '{"deployment_id":"%s"}' "$LAZYMIND_ASSISTANT_DEPLOYMENT_ID")
    if [ "$action" != connect ]; then
        # A project-scoped volume makes the browser identity survive frontend
        # recreation. A different context may never replace an existing claim.
        MSYS_NO_PATHCONV=1 docker compose "$@" exec -T frontend sh -eu -c '
            path=/usr/share/nginx/html/_local/assistant-bridge-deployment
            if [ ! -e "$path" ]; then
                temporary=$(mktemp "$path.XXXXXXXX")
                trap '\''rm -f "$temporary"'\'' EXIT
                printf "%s" "$1" > "$temporary"
                chmod 644 "$temporary"
                ln "$temporary" "$path" 2>/dev/null || test -f "$path"
            fi
            test "$(cat "$path")" = "$1"
        ' sh "$marker" || fail 'The selected Compose frontend could not publish its Assistant Bridge identity.'
    fi
    [ "$action" != publish ] || exit 0
    observed=$(curl --noproxy '*' --max-time 3 -fsS -- "$LAZYMIND_ASSISTANT_ORIGIN/_local/assistant-bridge-deployment") &&
        [ "$observed" = "$marker" ] ||
        fail 'The Compose frontend port does not serve the selected deployment identity.'
fi

checkout=$(pwd -P)
owner=$(printf '%s' "$checkout" | sha256)
LAZYMIND_ASSISTANT_OWNER_ID=compose-${owner%% *}
export LAZYMIND_ASSISTANT_DEPLOYMENT_ID LAZYMIND_ASSISTANT_DEPLOYMENT
export LAZYMIND_RUNTIME_PROFILE LAZYMIND_ASSISTANT_ORIGIN LAZYMIND_FRONTEND_PORT
export LAZYMIND_ASSISTANT_OWNER_ID
if [ "${LAZYMIND_ASSISTANT_WSL:-}" = 1 ]; then
    exec sh local/scripts/assistant-bridge-wsl.sh "$action"
fi
[ -x "$LAZYMIND_CLI_BIN" ] || fail 'No Assistant Bridge launcher found. Unable to verify its state.'
if [ "$action" = connect ]; then
    "$LAZYMIND_CLI_BIN" assistant status --client-id "$LAZYMIND_ASSISTANT_OWNER_ID" --server-url "$LAZYMIND_ASSISTANT_ORIGIN" >/dev/null
    exec "$LAZYMIND_CLI_BIN" internal agent codex connect
fi
if [ -n "$LAZYMIND_ASSISTANT_ORIGIN" ]; then
    set -- --server-url "$LAZYMIND_ASSISTANT_ORIGIN"
else
    set --
fi
exec "$LAZYMIND_CLI_BIN" assistant "$action" --client-id "$LAZYMIND_ASSISTANT_OWNER_ID" "$@"
