#!/usr/bin/env bash

set -Eeuo pipefail

readonly DEFAULT_DEPLOY_DIR="/opt/sub2api"

validate_target() {
  [[ "$1" =~ ^[0-9a-f]{40}$ ]] &&
    [[ "$2" == "ghcr.io/domenlee/sub2api:$1" ]]
}

verify_main_commit() {
  local target_sha="$1" main_sha
  main_sha="$(curl --fail --silent --show-error --connect-timeout 10 --max-time 30 --retry 2 \
    -H 'Accept: application/vnd.github+json' \
    https://api.github.com/repos/DomenLee/gptplusch-sub2api/git/ref/heads/main \
    | python3 -c 'import json,sys; print(json.load(sys.stdin)["object"]["sha"])')" || return 1
  if [[ "$main_sha" != "$target_sha" ]]; then
    echo "Deployment rejected: ${target_sha} is not the latest main commit (${main_sha}); deploy through the main GitHub Actions workflow." >&2
    return 1
  fi
}

render_compose() {
  python3 - "$1" "$2" "$3" <<'PY'
import json
import sys

source, output, image = sys.argv[1:]
with open(source, encoding="utf-8") as handle:
    config = json.load(handle)
app = config["services"]["sub2api"]
if not app.get("image"):
    raise SystemExit("Production Compose is missing the sub2api image")
app["image"] = image
with open(output, "w", encoding="utf-8") as handle:
    json.dump(config, handle, ensure_ascii=False, indent=2)
    handle.write("\n")
PY
}

wait_for_health() {
  local attempt state health
  for attempt in $(seq 1 "${1:-60}"); do
    state="$(docker inspect sub2api --format '{{.State.Status}}' 2>/dev/null || true)"
    health="$(docker inspect sub2api --format '{{if .State.Health}}{{.State.Health.Status}}{{end}}' 2>/dev/null || true)"
    echo "health attempt=${attempt} state=${state} health=${health}"
    if [[ "${health}" == healthy ]]; then
      return 0
    fi
    if [[ "${state}" == exited || "${state}" == dead ]]; then
      return 1
    fi
    sleep 5
  done
  return 1
}

main() {
  local target_sha="${1:?target commit SHA is required}"
  local image="${2:?target image is required}"
  validate_target "${target_sha}" "${image}"
  [[ "${EUID}" == 0 ]]
  # The root-owned controller repeats validation and journals every transition.
  exec python3 /usr/local/lib/sub2api/vultr_rollout.py deploy "${target_sha}" "${image}"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
