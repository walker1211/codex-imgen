#!/usr/bin/env bash
set -euo pipefail

mode=${1:-clean}
script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd "$script_dir/.." && pwd)

run_secret_scan() {
  local current_root=$1

  printf '==> secret scan\n'
  "$repo_root/scripts/secret-scan.sh" --current --current-root "$current_root" --history
}

run_checks() {
  local dir=$1

  printf '==> gofmt\n'
  unformatted=$(find "$dir" -path "$repo_root/.dist" -prune -o -name '*.go' -type f -print0 | xargs -0 gofmt -l)
  if [[ -n "$unformatted" ]]; then
    printf '%s\n' "$unformatted"
    exit 1
  fi

  printf '==> go vet\n'
  go -C "$dir" vet ./...

  printf '==> go test\n'
  go -C "$dir" test ./...

  printf '==> build\n'
  if [[ "$dir" == "$repo_root" ]]; then
    go -C "$dir" build -o "$IMGEN_CHECK_DIR/bin/" ./cmd/imgen ./cmd/skill-sync
  else
    (cd "$dir" && bash ./build.sh)
  fi
}

run_ci() {
  local dir=$repo_root
  if [[ "$mode" == clean ]]; then
    dir="$IMGEN_CHECK_DIR/source"
    mkdir "$dir"
    git -C "$repo_root" ls-files -z | tar -C "$repo_root" --null -T - -cf - | tar -x -C "$dir"
  fi
  run_secret_scan "$dir"
  python3 -B "$script_dir/test_check_workspace.py"
  run_checks "$dir"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  case "$mode" in
    clean|worktree)
      exec python3 -B "$script_dir/check-workspace.py" -- \
        bash -c 'source "$2"; run_ci' ci-local "$mode" "$script_dir/ci-local.sh"
      ;;
    *)
      printf 'usage: %s [clean|worktree]\n' "$0" >&2
      exit 2
      ;;
  esac
fi
