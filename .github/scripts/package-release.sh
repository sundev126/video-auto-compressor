#!/usr/bin/env bash
set -euo pipefail

version=${GITHUB_REF_NAME:?}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
ref="${IMAGE:?}:$version"
# Use the immutable index returned by the build, including on workflow reruns.
index=$(docker buildx imagetools inspect --raw "$IMAGE@${INDEX_DIGEST:?}")
mkdir dist
temp=$(mktemp -d)
container=
cleanup() {
  if [[ -n $container ]]; then docker rm "$container" >/dev/null; fi
  rm -rf "$temp"
}
trap cleanup EXIT

for arch in amd64 arm64; do
  digest=$(jq -er --arg arch "$arch" '
    [.manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch) | .digest]
    | if length == 1 then .[0] else error("Expected one image for linux/" + $arch) end
  ' <<< "$index")
  docker pull --platform "linux/$arch" "$IMAGE@$digest"

  # Extract without starting the container. The ARM binary needs no emulation here.
  container=$(docker create --platform "linux/$arch" "$IMAGE@$digest")
  docker cp "$container:/usr/local/bin/vac" "$temp/vac"
  docker rm "$container" >/dev/null
  container=
  tar -czf "dist/vac-$version-linux-$arch.tar.gz" README.md -C "$temp" vac
done

printf 'VAC_IMAGE=%s\n' "$ref" > "$temp/.env.example"
cat .env.example >> "$temp/.env.example"
tar -czf "dist/vac-$version-compose.tar.gz" docker-compose.yml docker-compose.intel.yml README.md \
  -C "$temp" .env.example
(cd dist && sha256sum ./*.tar.gz > SHA256SUMS)
