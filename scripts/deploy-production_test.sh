#!/usr/bin/env bash

set -Eeuo pipefail

project_root="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
source_script="$project_root/scripts/deploy-production.sh"

if [[ ! -x "$source_script" ]]; then
  echo "missing executable deployment script: $source_script" >&2
  exit 1
fi

workspace="$(mktemp -d)"
trap 'rm -rf "$workspace"' EXIT

repo="$workspace/repo"
bin_dir="$workspace/bin"
mkdir -p "$repo/scripts" "$repo/nginx/conf.d" "$bin_dir"
cp "$source_script" "$repo/scripts/deploy-production.sh"
chmod +x "$repo/scripts/deploy-production.sh"
awk '/^case "\$MODE" in/{exit} {print}' "$repo/scripts/deploy-production.sh" >"$repo/scripts/deploy-functions.sh"
: >"$repo/nginx/conf.d/00-real-ip.conf"
: >"$repo/nginx/api.atoman.org.conf"
: >"$repo/docker-compose.prod.yml"
printf "module deployment-fixture\n\ngo 1.26.10\n" >"$repo/go.mod"

cat >"$repo/.env.prod" <<'EOF'
DATABASE_TYPE=postgres
DATABASE_URL=postgres://atoman:compose-password@127.0.0.1:5432/atoman_prod?sslmode=disable
AUTH_CODE_SECRET=test-auth-code-secret
BASE_URL=https://api.example.test
S3_BUCKET=test-bucket
POSTGRES_PASSWORD=compose-password
REDIS_URL=redis://127.0.0.1:6379/0
EOF

cat >"$bin_dir/docker" <<'EOF'
#!/bin/sh
set -eu

[ "$1" = "compose" ] || exit 1
shift
if [ "$1" = "version" ]; then
  exit 0
fi

[ "$1" = "--env-file" ] || exit 1
[ "${2##*/}" = ".env.prod" ] || exit 1
[ "$3" = "-f" ] || exit 1
[ "${4##*/}" = "docker-compose.prod.yml" ] || exit 1
[ "$5" = "config" ] || exit 1
[ "$6" = "--quiet" ] || exit 1

: > "$DOCKER_CALL_FILE"
exit 0
EOF
chmod +x "$bin_dir/docker"

cat >"$bin_dir/go" <<'EOF'
#!/bin/sh
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then
  printf "%s\n" "${MOCK_GO_VERSION:-go1.26.10}"
  exit 0
fi
exit 1
EOF
chmod +x "$bin_dir/go"

source "$repo/scripts/deploy-functions.sh"
# Restore the fixture cleanup after sourcing deployment helper traps.
trap 'cleanup; rm -rf "$workspace"' EXIT
PATH="$bin_dir:$PATH"

check_prerequisites
for old_version in go1.24.4 go1.26.9; do
  if output="$(MOCK_GO_VERSION="$old_version" check_go_version 2>&1)"; then
    echo "expected old toolchain $old_version to be rejected" >&2
    exit 1
  fi
  printf '%s' "$output" | grep -q 'Go 1.26.10+ is required'
done
MOCK_GO_VERSION=go1.27.0 check_go_version
MOCK_GO_VERSION=go1.26.10 check_go_version
DOCKER_CALL_FILE="$workspace/docker-compose-config-called" run_compose config --quiet
[ -f "$workspace/docker-compose-config-called" ]

grep -q '^POSTGRES_PASSWORD=' "$repo/.env.prod"

sed '/^POSTGRES_PASSWORD=/d' "$repo/.env.prod" >"$repo/.env.prod.missing-password"
if output="$(
  (
    export ENV_FILE="$repo/.env.prod.missing-password"
    check_prerequisites
  ) 2>&1
)"; then
  echo "expected a missing POSTGRES_PASSWORD to fail prerequisites" >&2
  exit 1
fi
printf '%s' "$output" | grep -q 'missing POSTGRES_PASSWORD'

sed '/^REDIS_URL=/d' "$repo/.env.prod" >"$repo/.env.prod.missing-redis"
if output="$(
  (
    export ENV_FILE="$repo/.env.prod.missing-redis"
    check_prerequisites
  ) 2>&1
)"; then
  echo "expected a missing REDIS_URL to fail prerequisites" >&2
  exit 1
fi
printf '%s' "$output" | grep -q 'missing REDIS_URL'

sed 's#DATABASE_URL=postgres://atoman:compose-password#DATABASE_URL=postgres://atoman:database-password#' \
  "$repo/.env.prod" >"$repo/.env.prod.mismatched-password"
if output="$(
  (
    export ENV_FILE="$repo/.env.prod.mismatched-password"
    check_prerequisites
  ) 2>&1
)"; then
  echo "expected mismatched database credentials to fail prerequisites" >&2
  exit 1
fi
printf '%s' "$output" | grep -q 'DATABASE_URL password must match POSTGRES_PASSWORD'

# Mail releases must package every worker and the operator CLI, and
# preflight must reject incomplete staged releases without touching production.
TEMP_MAIL_BIN_DIR="$workspace/mail-workers"
mkdir -p "$TEMP_MAIL_BIN_DIR"
for component in "${MAIL_COMPONENTS[@]}"; do
  printf '#!/bin/sh\nexit 0\n' > "$TEMP_MAIL_BIN_DIR/$component"
  chmod 0755 "$TEMP_MAIL_BIN_DIR/$component"
done
staged="$workspace/staged"
mkdir -p "$staged"
stage_mail_components "$staged"
for component in "${MAIL_COMPONENTS[@]}"; do
  [ -x "$staged/$component" ] || { echo "missing staged mail component: $component" >&2; exit 1; }
done
rm -f "$TEMP_MAIL_BIN_DIR/mail_followup_worker"
if ( stage_mail_components "$workspace/broken-stage" ) 2>/dev/null; then
  echo "incomplete mail release was accepted" >&2
  exit 1
fi
# After a fast-forward the deployment must restart with the updated script,
# and only once: a second change after the restart aborts.
git -C "$repo" init -q
git -C "$repo" -c user.email=t@t -c user.name=t commit -q --allow-empty -m one
reexec_head="$(git -C "$repo" rev-parse HEAD)"
exec() { printf '%s\n' "$*" >"$workspace/reexec-call"; }
( restart_if_source_changed "$reexec_head" )
[ ! -f "$workspace/reexec-call" ] || { echo "restarted without a source change" >&2; exit 1; }
git -C "$repo" -c user.email=t@t -c user.name=t commit -q --allow-empty -m two
MODE=update
( restart_if_source_changed "$reexec_head" ) >/dev/null
grep -qx "$repo/scripts/deploy-production.sh update" "$workspace/reexec-call"
if ( ATOMAN_DEPLOY_REEXEC=1 restart_if_source_changed "$reexec_head" ) >/dev/null 2>&1; then
  echo "expected a second source change after restart to abort" >&2
  exit 1
fi
unset -f exec

echo "deployment environment and mail release checks passed"
