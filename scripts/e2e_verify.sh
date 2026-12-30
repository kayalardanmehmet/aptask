#!/usr/bin/env bash
set -euo pipefail

# End-to-end verification script for aptask:
#   1. Production Docker image & docker-compose (zero-config local storage, healthcheck,
#      SPA/API routing, cache headers, restart persistence, and Litestream profile validation)
#   2. Real git repository + real `aptask` CLI daemon + real AI CLI runners (`agy` and `claude`):
#      login -> init -> daemon -> attachment sync -> worktree isolation -> copy_files & setup_command ->
#      live log streaming -> session ID capture -> commit & push -> in_review ->
#      comment resume -> 2nd commit -> done auto-cleanup.
#
# Usage:
#   ./scripts/e2e_verify.sh [--runners agy,claude] [--docker-only] [--build] [--port 18880]

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RUNNERS_ARG=""
DOCKER_ONLY=0
REBUILD_DOCKER=0
PORT=18880

while [ $# -gt 0 ]; do
  case "$1" in
    --runners)
      RUNNERS_ARG="$2"
      shift 2
      ;;
    --docker-only)
      DOCKER_ONLY=1
      shift
      ;;
    --build)
      REBUILD_DOCKER=1
      shift
      ;;
    --port)
      PORT="$2"
      shift 2
      ;;
    -h|--help)
      sed -n '4,15p' "$0"
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 1
      ;;
  esac
done

PROJECT_NAME="aptask-e2e-$$"
BASE_URL="http://127.0.0.1:${PORT}"
ADMIN_EMAIL="e2e-admin@example.com"
ADMIN_PASS="e2e-strong-password-123"
TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/aptask-e2e.XXXXXX")"
DAEMON_PID=""

log() {
  printf '\n\033[1;36m==> %s\033[0m\n' "$*"
}

pass() {
  printf '\033[0;32m  ✓ %s\033[0m\n' "$*"
}

fail() {
  printf '\033[0;31m  ✗ %s\033[0m\n' "$*" >&2
  if [ -n "${DAEMON_LOG:-}" ] && [ -f "$DAEMON_LOG" ]; then
    echo "--- Daemon log tail ---" >&2
    tail -n 60 "$DAEMON_LOG" >&2 || true
  fi
  docker compose -p "$PROJECT_NAME" -f "$ROOT_DIR/deploy/docker-compose.yml" logs --tail=40 2>&1 >&2 || true
  exit 1
}

cleanup() {
  if [ -n "$DAEMON_PID" ] && kill -0 "$DAEMON_PID" 2>/dev/null; then
    kill "$DAEMON_PID" 2>/dev/null || true
    wait "$DAEMON_PID" 2>/dev/null || true
  fi
  docker compose -p "$PROJECT_NAME" -f "$ROOT_DIR/deploy/docker-compose.yml" down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT INT TERM

json_get() {
  python3 -c '
import json, sys
data = json.load(sys.stdin)
cur = data
for part in sys.argv[1].split("."):
    if isinstance(cur, list):
        cur = cur[int(part)]
    elif isinstance(cur, dict):
        cur = cur.get(part)
    else:
        cur = None
        break
if cur is None:
    print("")
elif isinstance(cur, bool):
    print("true" if cur else "false")
elif isinstance(cur, (dict, list)):
    print(json.dumps(cur))
else:
    print(cur)
' "$1"
}

# ---------------------------------------------------------------------------
# 1. Build CLI binary & Docker image if needed
# ---------------------------------------------------------------------------
log "Preparing aptask CLI binary and production Docker image"
if [ ! -x "$ROOT_DIR/bin/aptask" ]; then
  (cd "$ROOT_DIR" && make build-cli)
fi
APTASK_BIN="$ROOT_DIR/bin/aptask"
pass "CLI binary ready: $($APTASK_BIN version)"

if [ "$REBUILD_DOCKER" -eq 1 ] || ! docker image inspect aptask-server:local >/dev/null 2>&1; then
  (cd "$ROOT_DIR" && make docker-build)
fi
IMAGE_SIZE="$(docker image inspect aptask-server:local --format '{{.Size}}' | awk '{printf "%.1f MB", $1/1024/1024}')"
pass "Docker image ready: aptask-server:local (${IMAGE_SIZE})"

# Validate compose profiles (default, backup, restore)
docker compose -f "$ROOT_DIR/deploy/docker-compose.yml" config -q
docker compose -f "$ROOT_DIR/deploy/docker-compose.yml" --profile backup --profile restore config -q
pass "docker-compose.yml validated for default, backup, and restore profiles"

# ---------------------------------------------------------------------------
# 2. Boot containerized aptask-server (zero-config local storage)
# ---------------------------------------------------------------------------
log "Starting containerized aptask-server via docker compose (project=${PROJECT_NAME}, port=${PORT})"
COMPOSE_ENV_FILE="$TMP_ROOT/e2e.env"
cat > "$COMPOSE_ENV_FILE" <<EOF
APTASK_HOST_PORT=${PORT}
APTASK_BASE_URL=${BASE_URL}
APTASK_ADMIN_EMAIL=${ADMIN_EMAIL}
APTASK_ADMIN_NAME=E2E Admin
APTASK_ADMIN_PASSWORD=${ADMIN_PASS}
APTASK_STORAGE_DRIVER=local
EOF

# Run compose without requiring deploy/.env, overriding container_name via project isolation
E2E_COMPOSE_OVERRIDE="$TMP_ROOT/compose.override.yml"
cat > "$E2E_COMPOSE_OVERRIDE" <<EOF
services:
  aptask-server:
    container_name: ${PROJECT_NAME}-server
    env_file:
      - ${COMPOSE_ENV_FILE}
    healthcheck:
      interval: 2s
      timeout: 3s
      retries: 15
      start_period: 2s
EOF

APTASK_HOST_PORT="$PORT" docker compose \
  -p "$PROJECT_NAME" \
  -f "$ROOT_DIR/deploy/docker-compose.yml" \
  -f "$E2E_COMPOSE_OVERRIDE" \
  up -d --no-build aptask-server

# Wait for Docker HEALTHCHECK to report healthy
CONTAINER_ID="$(docker compose -p "$PROJECT_NAME" -f "$ROOT_DIR/deploy/docker-compose.yml" -f "$E2E_COMPOSE_OVERRIDE" ps -q aptask-server)"
for _ in $(seq 1 30); do
  HEALTH="$(docker inspect --format '{{.State.Health.Status}}' "$CONTAINER_ID" 2>/dev/null || echo "starting")"
  if [ "$HEALTH" = "healthy" ]; then
    break
  fi
  sleep 1
done
[ "${HEALTH:-}" = "healthy" ] || fail "Container did not become healthy (status=${HEALTH:-unknown})"
pass "Container reached Docker HEALTHCHECK status: healthy"

# Verify /api/health payload
HEALTH_JSON="$(curl -fsS "${BASE_URL}/api/health")"
[ "$(printf '%s' "$HEALTH_JSON" | json_get db)" = "ok" ] || fail "Unexpected /api/health: $HEALTH_JSON"
[ "$(printf '%s' "$HEALTH_JSON" | json_get storage)" = "local" ] || fail "Expected storage=local: $HEALTH_JSON"
[ "$(printf '%s' "$HEALTH_JSON" | json_get push_enabled)" = "true" ] || fail "Expected push_enabled=true: $HEALTH_JSON"
pass "/api/health verified (db=ok, storage=local, push_enabled=true, version=$(printf '%s' "$HEALTH_JSON" | json_get version))"

# Verify production SPA routing, cache headers & /api/* 404 JSON
API_404_CODE="$(curl -s -o "$TMP_ROOT/api404.json" -w '%{http_code}' "${BASE_URL}/api/nonexistent-endpoint")"
[ "$API_404_CODE" = "404" ] || fail "Expected 404 for unknown /api path, got ${API_404_CODE}"
grep -q '"error"' "$TMP_ROOT/api404.json" || fail "Expected JSON error body for unknown /api path"
pass "Unknown /api/* returns JSON 404"

INDEX_HEADERS="$(curl -fsSI "${BASE_URL}/")"
printf '%s' "$INDEX_HEADERS" | grep -iq 'cache-control: no-cache' || fail "Expected no-cache on /: $INDEX_HEADERS"
SW_HEADERS="$(curl -fsSI "${BASE_URL}/sw.js")"
printf '%s' "$SW_HEADERS" | grep -iq 'cache-control: no-cache' || fail "Expected no-cache on /sw.js: $SW_HEADERS"
ASSET_PATH="$(curl -fsS "${BASE_URL}/" | sed -n 's/.*src="\(\/assets\/[^"]*\)".*/\1/p' | head -n 1)"
[ -n "$ASSET_PATH" ] || fail "Could not find hashed JS asset in index.html"
ASSET_HEADERS="$(curl -fsSI "${BASE_URL}${ASSET_PATH}")"
printf '%s' "$ASSET_HEADERS" | grep -iq 'immutable' || fail "Expected immutable cache header on ${ASSET_PATH}: $ASSET_HEADERS"
pass "PWA static assets & Cache-Control headers verified (${ASSET_PATH})"

# ---------------------------------------------------------------------------
# 3. Admin Login, Project/Component/Worker Setup & Restart Persistence Check
# ---------------------------------------------------------------------------
log "Testing authentication, project creation, attachment persistence across container restart"
LOGIN_JSON="$(curl -fsS -X POST "${BASE_URL}/api/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${ADMIN_EMAIL}\",\"password\":\"${ADMIN_PASS}\"}")"
ADMIN_TOKEN="$(printf '%s' "$LOGIN_JSON" | json_get token)"
[ -n "$ADMIN_TOKEN" ] || fail "Failed to log in as admin: $LOGIN_JSON"
pass "Admin login succeeded"

PROJ_JSON="$(curl -fsS -X POST "${BASE_URL}/api/projects" \
  -H "Authorization: Bearer ${ADMIN_TOKEN}" \
  -H 'Content-Type: application/json' \
  -d '{"name":"E2E Verification","description":"Live Phase 6 E2E","components":[{"name":"Agy Repo","default_branch":"main"},{"name":"Claude Repo","default_branch":"main"}]}')"
PROJECT_ID="$(printf '%s' "$PROJ_JSON" | json_get project.id)"
AGY_COMP_ID="$(printf '%s' "$PROJ_JSON" | json_get project.components.0.id)"
CLAUDE_COMP_ID="$(printf '%s' "$PROJ_JSON" | json_get project.components.1.id)"
[ -n "$PROJECT_ID" ] && [ -n "$AGY_COMP_ID" ] && [ -n "$CLAUDE_COMP_ID" ] || fail "Failed to create project/components: $PROJ_JSON"
pass "Created project (${PROJECT_ID}) with components (${AGY_COMP_ID}, ${CLAUDE_COMP_ID})"

# Restart container to verify SQLite WAL volume persistence
APTASK_HOST_PORT="$PORT" docker compose \
  -p "$PROJECT_NAME" \
  -f "$ROOT_DIR/deploy/docker-compose.yml" \
  -f "$E2E_COMPOSE_OVERRIDE" \
  restart aptask-server >/dev/null

for _ in $(seq 1 20); do
  if curl -fsS "${BASE_URL}/api/health" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

PERSIST_JSON="$(curl -fsS "${BASE_URL}/api/projects/${PROJECT_ID}" -H "Authorization: Bearer ${ADMIN_TOKEN}")"
[ "$(printf '%s' "$PERSIST_JSON" | json_get project.id)" = "$PROJECT_ID" ] || fail "Project lost after container restart"
pass "SQLite WAL persistence across container restart verified"

if [ "$DOCKER_ONLY" -eq 1 ]; then
  log "Docker-only E2E verification completed successfully!"
  exit 0
fi

# ---------------------------------------------------------------------------
# 4. Real Git Repo + Worker Daemon + AI Runners (`agy` & `claude`)
# ---------------------------------------------------------------------------
if [ -n "$RUNNERS_ARG" ]; then
  IFS=',' read -r -a RUNNERS <<< "$RUNNERS_ARG"
else
  RUNNERS=()
  command -v agy >/dev/null 2>&1 && RUNNERS+=(agy)
  command -v claude >/dev/null 2>&1 && RUNNERS+=(claude)
fi

if [ "${#RUNNERS[@]}" -eq 0 ]; then
  fail "No AI CLI runners (agy or claude) found in PATH"
fi

# Mint worker token
WORKER_JSON="$(curl -fsS -X POST "${BASE_URL}/api/workers" \
  -H "Authorization: Bearer ${ADMIN_TOKEN}" \
  -H 'Content-Type: application/json' \
  -d '{"name":"E2E Workstation","max_concurrency":1}')"
WORKER_ID="$(printf '%s' "$WORKER_JSON" | json_get worker.id)"
WORKER_TOKEN="$(printf '%s' "$WORKER_JSON" | json_get token)"
[ -n "$WORKER_ID" ] && [ -n "$WORKER_TOKEN" ] || fail "Failed to create worker: $WORKER_JSON"
pass "Minted worker (${WORKER_ID})"

export APTASK_CONFIG_PATH="$TMP_ROOT/aptask-config.json"
WORKTREES_DIR="$TMP_ROOT/worktrees"

"$APTASK_BIN" login --server "$BASE_URL" --token "$WORKER_TOKEN" --worktrees-dir "$WORKTREES_DIR" >/dev/null
pass "aptask login succeeded with isolated config (${APTASK_CONFIG_PATH})"

setup_git_repo() {
  local name="$1"
  local comp_id="$2"
  local runner="$3"
  local bare_dir="$TMP_ROOT/origin-${name}.git"
  local repo_dir="$TMP_ROOT/repo-${name}"

  git init --bare -b main "$bare_dir" >/dev/null 2>&1
  git init -b main "$repo_dir" >/dev/null 2>&1
  git -C "$repo_dir" config user.name "E2E Tester"
  git -C "$repo_dir" config user.email "e2e@example.com"
  git -C "$repo_dir" remote add origin "$bare_dir"

  cat > "$repo_dir/README.md" <<'EOF'
# E2E Sample Repository

This repository is used for aptask Phase 6 end-to-end verification.
EOF
  cat > "$repo_dir/.gitignore" <<'EOF'
.env
.setup-ran
.aptask.json
EOF
  printf 'E2E_ENV_MARKER=copied-from-main-repo\n' > "$repo_dir/.env"

  git -C "$repo_dir" add README.md .gitignore
  git -C "$repo_dir" commit -m "chore: initial commit" >/dev/null 2>&1
  git -C "$repo_dir" push -u origin main >/dev/null 2>&1

  (
    cd "$repo_dir"
    "$APTASK_BIN" init \
      --non-interactive \
      --component "$comp_id" \
      --runner "$runner" \
      --base-branch main \
      --copy-files ".env" \
      --setup "echo setup-ok > .setup-ran" \
      --auto-pr=false \
      --timeout 5 >/dev/null
  )
  pass "Initialized real git repo for runner=${runner} (${repo_dir} -> ${bare_dir})"
}

for r in "${RUNNERS[@]}"; do
  if [ "$r" = "agy" ]; then
    setup_git_repo "agy" "$AGY_COMP_ID" "agy"
  elif [ "$r" = "claude" ]; then
    setup_git_repo "claude" "$CLAUDE_COMP_ID" "claude"
  else
    fail "Unsupported runner in --runners: $r"
  fi
done

# Start real aptask daemon
DAEMON_LOG="$TMP_ROOT/daemon.log"
"$APTASK_BIN" daemon >"$DAEMON_LOG" 2>&1 &
DAEMON_PID=$!

# Wait for worker status=online
for _ in $(seq 1 20); do
  W_STATUS="$(curl -fsS "${BASE_URL}/api/workers" -H "Authorization: Bearer ${ADMIN_TOKEN}" \
    | python3 -c 'import json,sys; ws=json.load(sys.stdin)["workers"]; print(next((w["status"] for w in ws if w["id"]==sys.argv[1]), ""))' "$WORKER_ID")"
  if [ "$W_STATUS" = "online" ]; then
    break
  fi
  sleep 1
done
[ "${W_STATUS:-}" = "online" ] || fail "Worker daemon did not come online (status=${W_STATUS:-unknown})"
pass "aptask daemon connected over WebSocket (worker status=online)"

wait_for_task_status() {
  local task_id="$1"
  local target="$2"
  local timeout_secs="${3:-240}"
  local last_status=""
  local start_ts
  start_ts="$(date +%s)"
  while true; do
    local detail status
    detail="$(curl -fsS "${BASE_URL}/api/tasks/${task_id}" -H "Authorization: Bearer ${ADMIN_TOKEN}")"
    status="$(printf '%s' "$detail" | json_get task.status)"
    if [ "$status" != "$last_status" ]; then
      printf '    [task %s] status -> %s\n' "$task_id" "$status"
      last_status="$status"
    fi
    if [ "$status" = "$target" ]; then
      return 0
    fi
    if [ "$status" = "failed" ]; then
      echo "$detail" >&2
      fail "Task ${task_id} transitioned to failed while waiting for ${target}"
    fi
    if [ "$status" = "needs_input" ] && [ "$target" != "needs_input" ]; then
      echo "$detail" >&2
      fail "Task ${task_id} asked for input unexpectedly while waiting for ${target}"
    fi
    local now
    now="$(date +%s)"
    if [ $((now - start_ts)) -ge "$timeout_secs" ]; then
      echo "$detail" >&2
      fail "Timed out after ${timeout_secs}s waiting for task ${task_id} to reach ${target} (last=${status})"
    fi
    sleep 2
  done
}

verify_runner_e2e() {
  local runner="$1"
  local comp_id="$2"
  local comp_slug="$3"
  local bare_dir="$TMP_ROOT/origin-${runner}.git"
  local runner_upper
  runner_upper="$(printf '%s' "$runner" | tr '[:lower:]' '[:upper:]')"
  local secret_token="APTASK_E2E_${runner_upper}_TOKEN_9482"

  log "Running full live E2E lifecycle with runner=${runner}"

  # 1. Create task in backlog so we can upload attachment before queueing
  local task_json task_id
  task_json="$(curl -fsS -X POST "${BASE_URL}/api/tasks" \
    -H "Authorization: Bearer ${ADMIN_TOKEN}" \
    -H 'Content-Type: application/json' \
    -d "$(python3 -c 'import json,sys; print(json.dumps({
      "project_id": sys.argv[1],
      "component_id": sys.argv[2],
      "title": f"Create E2E verification note ({sys.argv[3]})",
      "description": "Read the attached spec-token.txt file listed under Attachments in this worktree (.aptask/attachments/). Create a new file named E2E_RESULT.txt in the repository root containing exactly two lines:\nLine 1: the exact token string found inside the attached spec-token.txt file\nLine 2: runner=" + sys.argv[3] + "\nDo not ask questions; complete the change directly and return status completed.",
      "status": "backlog",
      "priority": "high"
    }))' "$PROJECT_ID" "$comp_id" "$runner")")"
  task_id="$(printf '%s' "$task_json" | json_get task.id)"
  [ -n "$task_id" ] || fail "Failed to create task for ${runner}: $task_json"

  # 2. Upload attachment
  local att_file="$TMP_ROOT/spec-token-${runner}.txt"
  printf '%s\n' "$secret_token" > "$att_file"
  curl -fsS -X POST "${BASE_URL}/api/tasks/${task_id}/attachments" \
    -H "Authorization: Bearer ${ADMIN_TOKEN}" \
    -F "files=@${att_file};filename=spec-token.txt" >/dev/null
  pass "Created task ${task_id} and uploaded spec-token.txt attachment"

  # 3. Queue task to ready
  curl -fsS -X PATCH "${BASE_URL}/api/tasks/${task_id}" \
    -H "Authorization: Bearer ${ADMIN_TOKEN}" \
    -H 'Content-Type: application/json' \
    -d '{"status":"ready"}' >/dev/null

  # 4. Wait for AI execution -> in_review
  wait_for_task_status "$task_id" "in_review" 240

  local detail branch session_id runs_count comments_count logs_count
  detail="$(curl -fsS "${BASE_URL}/api/tasks/${task_id}" -H "Authorization: Bearer ${ADMIN_TOKEN}")"
  branch="$(printf '%s' "$detail" | json_get task.branch_name)"
  session_id="$(printf '%s' "$detail" | json_get task.ai_session_id)"
  runs_count="$(printf '%s' "$detail" | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["runs"]))')"
  comments_count="$(printf '%s' "$detail" | python3 -c 'import json,sys; print(len([c for c in json.load(sys.stdin)["comments"] if c["author_type"]=="ai"]))')"
  logs_count="$(curl -fsS "${BASE_URL}/api/tasks/${task_id}/logs" -H "Authorization: Bearer ${ADMIN_TOKEN}" \
    | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["logs"]))')"

  [ -n "$branch" ] || fail "Expected branch_name on task ${task_id}"
  [ -n "$session_id" ] || fail "Expected captured ai_session_id for ${runner}"
  [ "$runs_count" -ge 1 ] || fail "Expected >=1 task_runs"
  [ "$comments_count" -ge 1 ] || fail "Expected AI summary comment"
  [ "$logs_count" -ge 2 ] || fail "Expected streamed task_logs (got ${logs_count})"

  # Verify worktree bootstrap (.env + .setup-ran + .aptask/attachments)
  local wt_path="${WORKTREES_DIR}/${comp_slug}/task-${task_id}"
  [ -f "${wt_path}/.env" ] || fail "copy_files did not copy .env into ${wt_path}"
  [ -f "${wt_path}/.setup-ran" ] || fail "setup_command did not create .setup-ran in ${wt_path}"
  ls "${wt_path}/.aptask/attachments/"*spec-token*.txt >/dev/null 2>&1 || fail "Attachment not synced to ${wt_path}/.aptask/attachments/"

  # Verify branch pushed to bare origin and file contains secret token from attachment
  local first_sha pushed_content
  first_sha="$(git -C "$bare_dir" rev-parse "refs/heads/${branch}")" || fail "Branch ${branch} not pushed to ${bare_dir}"
  pushed_content="$(git -C "$bare_dir" show "refs/heads/${branch}:E2E_RESULT.txt")" || fail "E2E_RESULT.txt missing on branch ${branch}"
  printf '%s' "$pushed_content" | grep -q "$secret_token" || fail "E2E_RESULT.txt did not contain synced attachment token ${secret_token}: ${pushed_content}"
  if git -C "$bare_dir" ls-tree -r --name-only "refs/heads/${branch}" | grep -q '^\.aptask/'; then
    fail ".aptask/ internal directory was accidentally committed to git"
  fi
  pass "Initial ${runner} run verified (session=${session_id}, branch=${branch}, sha=${first_sha:0:7}, logs=${logs_count})"

  # 5. Resume / Revise via comment (triggers_resume=true)
  curl -fsS -X POST "${BASE_URL}/api/tasks/${task_id}/comments" \
    -H "Authorization: Bearer ${ADMIN_TOKEN}" \
    -H 'Content-Type: application/json' \
    -d '{"body":"Append a third line `resumed=ok` to E2E_RESULT.txt without removing existing lines, then complete.","triggers_resume":true}' >/dev/null
  pass "Submitted revision comment (triggers_resume=true) for ${runner}"

  wait_for_task_status "$task_id" "in_review" 240

  local second_sha resumed_content runs_after
  second_sha="$(git -C "$bare_dir" rev-parse "refs/heads/${branch}")"
  [ "$second_sha" != "$first_sha" ] || fail "Expected a new commit SHA after resume (still ${first_sha})"
  resumed_content="$(git -C "$bare_dir" show "refs/heads/${branch}:E2E_RESULT.txt")"
  printf '%s' "$resumed_content" | grep -q "resumed=ok" || fail "Expected 'resumed=ok' in E2E_RESULT.txt after resume: ${resumed_content}"
  runs_after="$(curl -fsS "${BASE_URL}/api/tasks/${task_id}" -H "Authorization: Bearer ${ADMIN_TOKEN}" \
    | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["runs"]))')"
  [ "$runs_after" -ge 2 ] || fail "Expected >=2 runs after resume (got ${runs_after})"
  pass "Resume flow verified for ${runner} (same session=${session_id}, new sha=${second_sha:0:7}, runs=${runs_after})"

  # 6. Move task to done -> verify automatic worktree cleanup
  curl -fsS -X PATCH "${BASE_URL}/api/tasks/${task_id}" \
    -H "Authorization: Bearer ${ADMIN_TOKEN}" \
    -H 'Content-Type: application/json' \
    -d '{"status":"done"}' >/dev/null

  for _ in $(seq 1 20); do
    if [ ! -d "$wt_path" ]; then
      break
    fi
    sleep 1
  done
  [ ! -d "$wt_path" ] || fail "Worktree ${wt_path} was not automatically cleaned up after task marked done"
  pass "Automatic local worktree cleanup on Done verified for ${runner}"
}

for r in "${RUNNERS[@]}"; do
  if [ "$r" = "agy" ]; then
    verify_runner_e2e "agy" "$AGY_COMP_ID" "agy-repo"
  elif [ "$r" = "claude" ]; then
    verify_runner_e2e "claude" "$CLAUDE_COMP_ID" "claude-repo"
  fi
done

log "All Phase 6 end-to-end verification checks PASSED!"
