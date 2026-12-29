#!/usr/bin/env bash
set -Eeuo pipefail

# Non-interactive root shells may omit sbin directories needed by deployment checks.
export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin${PATH:+:$PATH}"

MODE="${1:-update}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_DIR="$(cd "$SCRIPT_DIR/.." && pwd -P)"

SERVICE_NAME="${ATOMAN_SERVICE_NAME:-atoman-backend}"
SERVICE_FILE="/etc/systemd/system/${SERVICE_NAME}.service"
WORKER_SERVICE_NAME="${ATOMAN_MUSIC_IMPORT_WORKER_SERVICE_NAME:-atoman-music-import-worker}"
WORKER_SERVICE_FILE="/etc/systemd/system/${WORKER_SERVICE_NAME}.service"
VIDEO_WORKER_SERVICE_NAME="${ATOMAN_VIDEO_WORKER_SERVICE_NAME:-atoman-video-worker}"
VIDEO_WORKER_SERVICE_FILE="/etc/systemd/system/${VIDEO_WORKER_SERVICE_NAME}.service"
ENV_FILE="${ATOMAN_ENV_FILE:-$REPO_DIR/.env.prod}"
COMPOSE_FILE="${ATOMAN_COMPOSE_FILE:-$REPO_DIR/docker-compose.prod.yml}"
CERT_DIR="${ATOMAN_CERT_DIR:-$REPO_DIR/nginx/ssl}"
NGINX_REAL_IP_SOURCE="$REPO_DIR/nginx/conf.d/00-real-ip.conf"
NGINX_SITE_SOURCE="$REPO_DIR/nginx/api.atoman.org.conf"
NGINX_REAL_IP_TARGET="/etc/nginx/conf.d/00-real-ip.conf"
NGINX_SITE_TARGET="/etc/nginx/conf.d/api.atoman.org.conf"
LOCAL_HEALTH_URL="${ATOMAN_LOCAL_HEALTH_URL:-http://127.0.0.1:8080/api/v1/site/access}"
PUBLIC_HEALTH_URL="${ATOMAN_PUBLIC_HEALTH_URL:-https://api.atoman.org/api/v1/site/access}"
LOCK_FILE="${ATOMAN_DEPLOY_LOCK_FILE:-/tmp/atoman-backend-deploy.lock}"
STATE_DIR="${ATOMAN_STATE_DIR:-/var/lib/$SERVICE_NAME}"

TEMP_BINARY=""
TEMP_WORKER_BINARY=""
TEMP_VIDEO_WORKER_BINARY=""
TEMP_MIGRATE_BINARY=""
TEMP_MAIL_BIN_DIR=""
MAIL_COMPONENTS=(mail_outbox_worker mail_maintenance_worker mail_external_sync_worker mail_followup_worker newsletter_worker mail_admin)
BACKUP_BINARY=""
BACKUP_WORKER_BINARY=""

log() {
  printf '[deploy] %s\n' "$*"
}

die() {
  printf '[deploy] ERROR: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Usage: scripts/deploy-production.sh <install|update|check>

  install  First deployment: configure PostgreSQL, systemd, Nginx and start backend.
  update   Fast-forward main, rebuild, restart and roll back the binary on failure.
  check    Validate production prerequisites without changing the system.

Required before install:
  - Git, the Go version required by go.mod, Docker Compose, systemd, Nginx and curl
  - .env.prod
  - nginx/ssl/atoman.org.pem and nginx/ssl/atoman.org.key
EOF
}

cleanup() {
  [[ -z "$TEMP_BINARY" ]] || rm -f "$TEMP_BINARY"
  [[ -z "$TEMP_WORKER_BINARY" ]] || rm -f "$TEMP_WORKER_BINARY"
  [[ -z "$TEMP_VIDEO_WORKER_BINARY" ]] || rm -f "$TEMP_VIDEO_WORKER_BINARY"
  [[ -z "$TEMP_MIGRATE_BINARY" ]] || rm -f "$TEMP_MIGRATE_BINARY"
  [[ -z "$TEMP_MAIL_BIN_DIR" ]] || rm -rf -- "$TEMP_MAIL_BIN_DIR"
}
trap cleanup EXIT

run_root() {
  if [[ "$EUID" -eq 0 ]]; then
    "$@"
  else
    sudo "$@"
  fi
}

require_command() {
  command -v "$1" >/dev/null 2>&1 || die "missing command: $1"
}

require_file() {
  [[ -f "$1" ]] || die "missing file: $1"
}

run_compose() {
  docker compose --env-file "$ENV_FILE" -f "$COMPOSE_FILE" "$@"
}

validate_database_credentials() {
  local database_url database_url_password postgres_password

  database_url="$(sed -n 's/^DATABASE_URL=//p' "$ENV_FILE" | head -n 1)"
  database_url_password="$(printf '%s\n' "$database_url" | sed -nE 's#^[^:]+://[^:]+:([^@]*)@.*#\1#p')"
  postgres_password="$(sed -n 's/^POSTGRES_PASSWORD=//p' "$ENV_FILE" | head -n 1)"

  [[ -n "$database_url_password" ]] || die "DATABASE_URL must include a password"
  [[ "$database_url_password" == "$postgres_password" ]] \
    || die "DATABASE_URL password must match POSTGRES_PASSWORD"
}

check_go_version() {
  local version required major minor patch required_major required_minor required_patch
  require_file "$REPO_DIR/go.mod"
  required="$(awk '$1 == "go" { print $2; exit }' "$REPO_DIR/go.mod")"
  [[ "$required" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]] || die "go.mod has no valid Go version"
  # Resolve the toolchain inside this repository, not the caller's directory.
  version="$(cd "$REPO_DIR" && go env GOVERSION)"
  version="${version#go}"
  [[ "$version" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]] || die "unsupported Go toolchain: $version"
  IFS=. read -r major minor patch <<<"$version"
  IFS=. read -r required_major required_minor required_patch <<<"$required"
  patch="${patch:-0}"
  required_patch="${required_patch:-0}"
  if (( major < required_major ||
        (major == required_major && minor < required_minor) ||
        (major == required_major && minor == required_minor && patch < required_patch) )); then
    die "Go $required+ is required by go.mod, found go$version"
  fi
}

check_prerequisites() {
  local command_name required_env
  for command_name in git go docker curl flock systemctl nginx install; do
    require_command "$command_name"
  done
  if [[ "$EUID" -ne 0 ]]; then
    require_command sudo
  fi

  docker compose version >/dev/null 2>&1 || die "Docker Compose plugin is required"
  check_go_version

  require_file "$ENV_FILE"
  require_file "$COMPOSE_FILE"
  require_file "$NGINX_REAL_IP_SOURCE"
  require_file "$NGINX_SITE_SOURCE"

  for required_env in DATABASE_TYPE DATABASE_URL AUTH_CODE_SECRET BASE_URL S3_BUCKET POSTGRES_PASSWORD REDIS_URL; do
    grep -q "^${required_env}=" "$ENV_FILE" || die "$ENV_FILE is missing $required_env"
  done
  validate_database_credentials

  if [[ "$MODE" == "install" ]]; then
    require_file "$CERT_DIR/atoman.org.pem"
    require_file "$CERT_DIR/atoman.org.key"
  fi
}

require_clean_main() {
  local branch
  branch="$(git -C "$REPO_DIR" branch --show-current)"
  [[ "$branch" == "main" ]] || die "deployment requires main branch, found: ${branch:-detached HEAD}"
  [[ -z "$(git -C "$REPO_DIR" status --porcelain --untracked-files=normal)" ]] \
    || die "backend worktree has uncommitted files"
}

sync_source() {
  require_clean_main
  log "Fetching origin/main"
  git -C "$REPO_DIR" fetch origin main
  git -C "$REPO_DIR" merge --ff-only origin/main
}

# 拉到新代码后，用新版本的脚本重新执行一遍部署。
# 否则本进程里还是旧脚本的变量和函数（例如 MAIL_COMPONENTS），会和新版 activate-runtime.py 对不上。
restart_if_source_changed() {
  local before="$1" after
  after="$(git -C "$REPO_DIR" rev-parse HEAD)"
  [[ "$after" != "$before" ]] || return 0
  [[ "${ATOMAN_DEPLOY_REEXEC:-}" != "1" ]] || die "source changed again after restart; aborting"
  log "Source updated to ${after:0:12}; restarting with the updated deployment script"
  ATOMAN_DEPLOY_REEXEC=1 exec "$REPO_DIR/scripts/deploy-production.sh" "$MODE"
}

wait_for_postgres() {
  local container_id state
  container_id="$(run_compose ps -q postgres)"
  [[ -n "$container_id" ]] || die "PostgreSQL container was not created"

  for _ in {1..30}; do
    state="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$container_id")"
    if [[ "$state" == "healthy" || "$state" == "running" ]]; then
      log "PostgreSQL is $state"
      return 0
    fi
    sleep 2
  done
  die "PostgreSQL did not become healthy"
}

wait_for_redis() {
  local container_id state
  container_id="$(run_compose ps -q redis)"
  [[ -n "$container_id" ]] || die "Redis container was not created"

  for _ in {1..30}; do
    state="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$container_id")"
    if [[ "$state" == "healthy" || "$state" == "running" ]]; then
      log "Redis is $state"
      return 0
    fi
    sleep 2
  done
  die "Redis did not become healthy"
}

start_postgres() {
  log "Starting local PostgreSQL and Redis"
  run_compose up -d postgres redis
  wait_for_postgres
  wait_for_redis
}

build_backend() {
  TEMP_BINARY="$(mktemp "$REPO_DIR/.start_server.new.XXXXXX")"
  TEMP_WORKER_BINARY="$(mktemp "$REPO_DIR/.music_import_worker.new.XXXXXX")"
  TEMP_VIDEO_WORKER_BINARY="$(mktemp "$REPO_DIR/.video_worker.new.XXXXXX")"
  TEMP_MIGRATE_BINARY="$(mktemp "$REPO_DIR/.migrate.new.XXXXXX")"
  TEMP_MAIL_BIN_DIR="$(mktemp -d "$REPO_DIR/.mail-workers.new.XXXXXX")"
  log "Building backend"
  (
    cd "$REPO_DIR"
    go build ./...
    go build -trimpath -o "$TEMP_BINARY" ./cmd/start_server
    go build -trimpath -o "$TEMP_WORKER_BINARY" ./cmd/music_import_worker
    go build -trimpath -o "$TEMP_VIDEO_WORKER_BINARY" ./cmd/video_worker
    for mail_component in "${MAIL_COMPONENTS[@]}"; do
      go build -buildvcs=false -trimpath -o "$TEMP_MAIL_BIN_DIR/$mail_component" "./cmd/$mail_component"
    done
    go build -trimpath -o "$TEMP_MIGRATE_BINARY" ./cmd/migrate
  )
  chmod 0755 "$TEMP_BINARY"
  chmod 0755 "$TEMP_WORKER_BINARY"
  chmod 0755 "$TEMP_VIDEO_WORKER_BINARY"
  chmod 0755 "$TEMP_MIGRATE_BINARY"
}

run_database_migrations() {
  log "Running database migrations"
  run_root "$TEMP_MIGRATE_BINARY" -env "$ENV_FILE"
}

install_systemd_unit() {
  local default_service_user service_user service_group unit_tmp
  default_service_user="${SUDO_USER:-$(id -un)}"
  service_user="${ATOMAN_SERVICE_USER:-$default_service_user}"
  service_group="${ATOMAN_SERVICE_GROUP:-$(id -gn "$service_user")}"
  unit_tmp="$(mktemp)"

  cat >"$unit_tmp" <<EOF
[Unit]
Description=Atoman Backend
After=network-online.target docker.service
Wants=network-online.target
Requires=docker.service

[Service]
Type=simple
User=$service_user
Group=$service_group
WorkingDirectory=$REPO_DIR
EnvironmentFile=$ENV_FILE
Environment=ENV=production
Environment=GIN_MODE=release
Environment=PORT=8080
ExecStart=$REPO_DIR/start_server --mode prod
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF

  run_root install -m 0644 "$unit_tmp" "$SERVICE_FILE"
  rm -f "$unit_tmp"
  run_root systemctl daemon-reload
  run_root systemctl enable "$SERVICE_NAME" >/dev/null
}

install_music_import_worker_unit() {
  local default_service_user service_user service_group unit_tmp
  default_service_user="${SUDO_USER:-$(id -un)}"
  service_user="${ATOMAN_SERVICE_USER:-$default_service_user}"
  service_group="${ATOMAN_SERVICE_GROUP:-$(id -gn "$service_user")}"
  unit_tmp="$(mktemp)"

  cat >"$unit_tmp" <<EOF
[Unit]
Description=Atoman Music Import Worker
After=network-online.target ${SERVICE_NAME}.service
Wants=network-online.target

[Service]
Type=simple
User=$service_user
Group=$service_group
WorkingDirectory=$REPO_DIR
EnvironmentFile=$ENV_FILE
ExecStart=$REPO_DIR/music_import_worker
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF

  run_root install -m 0644 "$unit_tmp" "$WORKER_SERVICE_FILE"
  rm -f "$unit_tmp"
  run_root systemctl daemon-reload
  run_root systemctl enable "$WORKER_SERVICE_NAME" >/dev/null
}

install_video_worker_unit() {
  local default_service_user service_user service_group unit_tmp
  default_service_user="${SUDO_USER:-$(id -un)}"
  service_user="${ATOMAN_SERVICE_USER:-$default_service_user}"
  service_group="${ATOMAN_SERVICE_GROUP:-$(id -gn "$service_user")}"
  unit_tmp="$(mktemp)"

  cat >"$unit_tmp" <<EOF
[Unit]
Description=Atoman Video Preview & Faststart Worker
After=network-online.target ${SERVICE_NAME}.service
Wants=network-online.target

[Service]
Type=simple
User=$service_user
Group=$service_group
WorkingDirectory=$REPO_DIR
EnvironmentFile=$ENV_FILE
ExecStart=$REPO_DIR/video_worker
Nice=10
IOSchedulingClass=idle
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF

  run_root install -m 0644 "$unit_tmp" "$VIDEO_WORKER_SERVICE_FILE"
  rm -f "$unit_tmp"
  run_root systemctl daemon-reload
  run_root systemctl enable "$VIDEO_WORKER_SERVICE_NAME" >/dev/null
}

install_nginx_config() {
  local nginx_backup had_real_ip=false had_site=false
  nginx_backup="$(mktemp -d)"

  run_root mkdir -p /etc/nginx/conf.d /etc/nginx/ssl
  if [[ -f "$NGINX_REAL_IP_TARGET" ]]; then
    had_real_ip=true
    run_root cp "$NGINX_REAL_IP_TARGET" "$nginx_backup/00-real-ip.conf"
  fi
  if [[ -f "$NGINX_SITE_TARGET" ]]; then
    had_site=true
    run_root cp "$NGINX_SITE_TARGET" "$nginx_backup/api.atoman.org.conf"
  fi

  if [[ "$MODE" == "install" ]]; then
    run_root install -m 0644 "$CERT_DIR/atoman.org.pem" /etc/nginx/ssl/api.atoman.org.pem
    run_root install -m 0600 "$CERT_DIR/atoman.org.key" /etc/nginx/ssl/api.atoman.org.key
  fi

  run_root install -m 0644 "$NGINX_REAL_IP_SOURCE" "$NGINX_REAL_IP_TARGET"
  run_root install -m 0644 "$NGINX_SITE_SOURCE" "$NGINX_SITE_TARGET"

  if ! run_root nginx -t; then
    if [[ "$had_real_ip" == true ]]; then
      run_root cp "$nginx_backup/00-real-ip.conf" "$NGINX_REAL_IP_TARGET"
    else
      run_root rm -f "$NGINX_REAL_IP_TARGET"
    fi
    if [[ "$had_site" == true ]]; then
      run_root cp "$nginx_backup/api.atoman.org.conf" "$NGINX_SITE_TARGET"
    else
      run_root rm -f "$NGINX_SITE_TARGET"
    fi
    rm -rf "$nginx_backup"
    die "Nginx configuration check failed; previous configuration restored"
  fi

  run_root systemctl enable nginx >/dev/null
  run_root systemctl reload-or-restart nginx
  rm -rf "$nginx_backup"
}

wait_for_url() {
  local url="$1"
  for _ in {1..30}; do
    if curl --fail --silent --show-error --max-time 5 "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  return 1
}

show_service_failure() {
  run_root systemctl status "$SERVICE_NAME" --no-pager -l || true
  run_root journalctl -u "$SERVICE_NAME" -n 80 --no-pager || true
}

rollback_binary() {
  [[ -n "$BACKUP_BINARY" && -f "$BACKUP_BINARY" ]] || return 1
  [[ -n "$BACKUP_WORKER_BINARY" && -f "$BACKUP_WORKER_BINARY" ]] || return 1
  log "Restoring the previous backend and music worker binaries together"
  run_root install -m 0755 "$BACKUP_BINARY" "$REPO_DIR/start_server" || return 1
  run_root install -m 0755 "$BACKUP_WORKER_BINARY" "$REPO_DIR/music_import_worker" || return 1
  run_root systemctl restart "$SERVICE_NAME" || return 1
  run_root systemctl restart "$WORKER_SERVICE_NAME" || return 1
  wait_for_url "$LOCAL_HEALTH_URL"
}

stage_mail_components() {
  local target_dir="$1" component
  # Fail before activation if any mail program is missing. Never silently
  # publish a two-binary backend release over an active mail installation.
  for component in "${MAIL_COMPONENTS[@]}"; do
    [[ -f "$TEMP_MAIL_BIN_DIR/$component" && -x "$TEMP_MAIL_BIN_DIR/$component" ]] || die "missing required mail component: $component"
  done
  for component in "${MAIL_COMPONENTS[@]}"; do
    install -m 0755 "$TEMP_MAIL_BIN_DIR/$component" "$target_dir/$component"
  done
}

activate_backend() {
  if [[ -f "${SERVICE_FILE}.d/90-managed-runtime.conf" ]]; then
    local staged_dir revision
    staged_dir="$(mktemp -d)"
    revision="$(git -C "$REPO_DIR" rev-parse HEAD)"
    install -m 0755 "$TEMP_BINARY" "$staged_dir/start_server"
    install -m 0755 "$TEMP_WORKER_BINARY" "$staged_dir/music_import_worker"
    if [[ -n "$TEMP_VIDEO_WORKER_BINARY" && -f "$TEMP_VIDEO_WORKER_BINARY" ]]; then
      install -m 0755 "$TEMP_VIDEO_WORKER_BINARY" "$staged_dir/video_worker"
    fi
    stage_mail_components "$staged_dir"
    if ! python3 "$REPO_DIR/scripts/ops/activate-runtime.py" --kind backend \
      --binary-directory "$staged_dir" --revision "$revision" --environment-file "$ENV_FILE"; then
      rm -rf "$staged_dir"
      die "managed runtime activation failed; previous service configuration restored"
    fi
    rm -rf "$staged_dir"
    return
  fi
  run_root mkdir -p "$STATE_DIR"
  if [[ -f "$REPO_DIR/start_server" ]]; then
    BACKUP_BINARY="$STATE_DIR/start_server.previous"
    run_root install -m 0755 "$REPO_DIR/start_server" "$BACKUP_BINARY"
  fi

  if [[ -f "$REPO_DIR/music_import_worker" ]]; then
    BACKUP_WORKER_BINARY="$STATE_DIR/music_import_worker.previous"
    run_root install -m 0755 "$REPO_DIR/music_import_worker" "$BACKUP_WORKER_BINARY"
  fi

  run_root install -m 0755 "$TEMP_BINARY" "$REPO_DIR/start_server"
  run_root install -m 0755 "$TEMP_WORKER_BINARY" "$REPO_DIR/music_import_worker"
  if [[ -n "$TEMP_VIDEO_WORKER_BINARY" && -f "$TEMP_VIDEO_WORKER_BINARY" ]]; then
    run_root install -m 0755 "$TEMP_VIDEO_WORKER_BINARY" "$REPO_DIR/video_worker"
  fi
  run_root chmod 0600 "$ENV_FILE"
  install_systemd_unit
  install_music_import_worker_unit
  if [[ -n "$TEMP_VIDEO_WORKER_BINARY" && -f "$TEMP_VIDEO_WORKER_BINARY" ]]; then
    install_video_worker_unit
  fi

  log "Restarting $SERVICE_NAME"
  if ! run_root systemctl restart "$SERVICE_NAME"; then
    show_service_failure
    rollback_binary || log "Rollback unavailable or failed; inspect both services before retrying"
    die "service restart failed"
  fi

  if ! run_root systemctl restart "$WORKER_SERVICE_NAME"; then
    run_root systemctl status "$WORKER_SERVICE_NAME" --no-pager -l || true
    rollback_binary || log "Rollback unavailable or failed; inspect both services before retrying"
    die "music import worker restart failed"
  fi

  if [[ -n "$TEMP_VIDEO_WORKER_BINARY" && -f "$TEMP_VIDEO_WORKER_BINARY" ]]; then
    if ! run_root systemctl restart "$VIDEO_WORKER_SERVICE_NAME"; then
      run_root systemctl status "$VIDEO_WORKER_SERVICE_NAME" --no-pager -l || true
      log "WARN: video worker restart failed; inspect $VIDEO_WORKER_SERVICE_NAME"
    fi
  fi

  if ! wait_for_url "$LOCAL_HEALTH_URL"; then
    show_service_failure
    rollback_binary || log "Rollback unavailable or failed; inspect both services before retrying"
    die "local health check failed"
  fi

  if ! wait_for_url "$PUBLIC_HEALTH_URL"; then
    show_service_failure
    rollback_binary || log "Rollback unavailable or failed; inspect both services before retrying"
    die "public health check failed"
  fi
}

check_runtime() {
  check_prerequisites
  log "Repository: $REPO_DIR"
  log "Environment: $ENV_FILE"
  log "Compose: $COMPOSE_FILE"

  if systemctl is-active --quiet docker; then
    log "Docker is active"
  else
    die "Docker is not active"
  fi

  log "Validating Compose configuration"
  run_compose config --quiet

  if [[ -f "$SERVICE_FILE" ]]; then
    if systemctl is-active --quiet "$SERVICE_NAME"; then
      log "$SERVICE_NAME is active"
    else
      log "$SERVICE_NAME is not active"
    fi
  else
    log "$SERVICE_NAME is not installed"
  fi

  if run_root nginx -t >/dev/null 2>&1; then
    log "Nginx configuration is valid"
  else
    die "Nginx configuration is invalid"
  fi
}

case "$MODE" in
  -h|--help|help)
    usage
    exit 0
    ;;
  install|update|check)
    ;;
  *)
    usage >&2
    die "unknown mode: $MODE"
    ;;
esac

# 重新执行时继承了已经持有锁的 9 号描述符，不能重新打开，否则会先释放锁。
if [[ "${ATOMAN_DEPLOY_REEXEC:-}" != "1" ]]; then
  exec 9>"$LOCK_FILE"
fi
flock -n 9 || die "another deployment is running"

if [[ "$MODE" == "check" ]]; then
  check_runtime
  exit 0
fi

check_prerequisites
SOURCE_BEFORE_SYNC="$(git -C "$REPO_DIR" rev-parse HEAD)"
sync_source
restart_if_source_changed "$SOURCE_BEFORE_SYNC"
start_postgres
build_backend
run_database_migrations
install_nginx_config
activate_backend

log "Deployment completed"
log "Commit: $(git -C "$REPO_DIR" rev-parse --short HEAD)"
