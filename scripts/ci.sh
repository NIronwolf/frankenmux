#!/usr/bin/env bash
# Run a command with CI's tools, for .gitea/workflows/check.yml: scripts/ci.sh make check
#
# It runs in a container of its own, started through the CI server's Docker. The tools are
# in an image (.gitea/ci.Dockerfile) and Go's caches in a Docker volume. Both stay on the
# server, so a job installs and unpacks nothing. Either can be deleted when no job is
# running: the next job makes it again.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
[[ ${GITHUB_ACTIONS:-} == true ]] || { echo "scripts/ci.sh only works in a CI job" >&2; exit 1; }

inputs=(.gitea/ci.Dockerfile scripts/windows-cross-deps.sh)
quarter() { date -d "$1" +%Yq%q; }
now=$(quarter today)
image=frankenmux-ci:$now-$(cat "${inputs[@]}" | sha256sum | cut -c1-12)
if ! docker image inspect "$image" >/dev/null 2>&1; then
  # Two jobs may do this at the same time. Docker shares the work, and both get the image.
  echo "Making the image $image"
  tar -c "${inputs[@]}" | docker build --pull --build-arg QUARTER="$now" --tag "$image" --file "${inputs[0]}" -
  # Remove our images from before the last quarter. Newer ones may be in use by other branches.
  last=$(quarter "$(date +%Y-%m-15) -3 months")
  docker image ls --format '{{.Repository}}:{{.Tag}}' frankenmux-ci | while read -r old; do
    [[ $old == frankenmux-ci:$now-* || $old == frankenmux-ci:$last-* ]] || docker image rm "$old" || true
  done
fi

# This job is itself a container, with the checkout in a volume. The command gets that
# volume, but not the job's access to Docker.
workspace=$(docker inspect "$(hostname)" |
  jq -er --arg dir "$PWD" '.[0].Mounts[] | select(.Type == "volume" and .Destination == $dir) | .Name')
# Cancelling a run does not stop this container, so the run that replaces it does.
name=frankenmux-ci-$(printf %s "${CI_GROUP:?}" | sha256sum | cut -c1-12)
docker rm --force "$name" >/dev/null 2>&1 || true
exec docker run --rm --init --name "$name" --tmpfs /tmp:rw,exec,size=6g \
  --volume "$workspace:$PWD" --workdir "$PWD" --volume frankenmux-ci:/cache "$image" "$@"
