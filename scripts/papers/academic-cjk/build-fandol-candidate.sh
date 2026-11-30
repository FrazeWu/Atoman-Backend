#!/bin/bash
# Build only. No production release, signing key, or service is touched.
set -euo pipefail
umask 077
base=atoman-papers-texlive:academic-cjk-candidate-20261125
expected=sha256:29321d21d7d552a72ac460004360d4a7c267c6d99f6b323d3ce951694755cf58
test "$(docker image inspect "$base" --format '{{.Id}}')" = "$expected"
package=texlive-lang-chinese_2024.20250309-1_all.deb
digest=583cd26483b79d32191a8d0a198e80546415d6eca4f23a4bedd253ebdb661291
context="$(realpath "${1:?authenticated package directory required}")"
test -f "$context/$package"
printf '%s  %s\n' "$digest" "$context/$package" | sha256sum -c -
repo="$(cd "$(dirname "$0")/../../.." && pwd)"
tag=atoman-papers-texlive:academic-cjk-fandol-candidate-20261130
docker build --pull=false --network=none --progress=plain --build-arg "BASE=$base" -f "$repo/scripts/papers/academic-cjk/Dockerfile.fandol" -t "$tag" "$context"
docker image inspect "$tag" --format '{{.Id}}'
