#!/bin/bash
# Runs the benchmark on Linux, in the Docker image of Playwright, which has the browser.
# usage: bench/run.sh [-n ROUNDS] [-base REVISION] [-with "DRIVER..."] [MEASURE...]
#
# saltimbanque runs beside the drivers of -with: playwright, and floor, which sends only
# the commands that the browser needs and checks nothing. DRIVER+fast draws frames as
# often as it can, as with ChromiumOptions.FastFrames. All get the same browser and
# pages, and the table fails when they do not leave the same page behind.
set -euo pipefail
cd "$(dirname "$0")/.."

rounds=10 base= with='playwright floor'
while [[ ${1:-} == -* ]]; do
  case $1 in
    -n) rounds=$2 ;;
    -base) base=$2 ;;
    -with) with=$2 ;;
    *) sed -n 2,8p bench/run.sh; exit 2 ;;
  esac
  shift 2
done
measures=${*:-form react long-page iframe requests clicks fills pages-1 pages-5 pages-10 tests-1 tests-4 tests-16}
version=1.66.1

work=$(mktemp -d)
container=
trap 'rm -rf "$work"; [[ -z $container ]] || docker rm -f "$container" >/dev/null' EXIT
arch=$(docker version --format '{{.Server.Arch}}')
build() { (cd "$1" && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$work/$2" ./bench); }
build . saltimbanque
# The site and the meter run from a file of their own: processes of the same file share
# memory, and the driver would count too little.
cp "$work/saltimbanque" "$work/helper"
drivers="saltimbanque $with"
# The library of the base under the benchmark of today: the numbers mean the same.
if [[ -n $base ]]; then
  mkdir "$work/tree"
  git archive "$base" | tar -x -C "$work/tree"
  rm -rf "$work/tree/bench"
  cp -R bench "$work/tree/bench"
  build "$work/tree" base
  rm -rf "$work/tree"
  drivers+=" base"
fi
cp bench/playwright.mjs bench/scenarios.json bench/*.js "$work"

container=$(docker run -d --init --shm-size 1g -w /bench "mcr.microsoft.com/playwright:v$version-noble" sleep infinity)
docker cp -q "$work/." "$container:/bench"
[[ $with != *playwright* ]] || docker exec "$container" npm install --silent --no-audit --no-fund "playwright@$version"

# The drivers take turns, and each round begins with another one.
docker exec -e ROUNDS="$rounds" -e DRIVERS="$drivers" -e MEASURES="$measures" "$container" bash -c '
  export SALTIMBANQUE_CHROMIUM=$(ls /ms-playwright/chromium_headless_shell-*/*/chrome-headless-shell)
  coproc ./helper serve
  read -r address <&"${COPROC[0]}"
  export "$address"
  drivers=($DRIVERS)
  for ((round = 0; round < ROUNDS; round++)); do
    for measure in $MEASURES; do
      for i in "${!drivers[@]}"; do
        driver=${drivers[(i + round) % ${#drivers[@]}]}
        case ${driver%+fast} in
          playwright) command=(node playwright.mjs "$measure") ;;
          floor) command=(./saltimbanque floor "$measure") ;;
          *) command=("./${driver%+fast}" run "$measure") ;;
        esac
        SWITCHES=
        [[ $driver != *+fast ]] || SWITCHES=--disable-frame-rate-limit
        export SWITCHES
        [[ $measure != pages-* && $measure != tests-* ]] || command=(./helper meter "${command[@]}")
        "${command[@]}" 2>&1 | sed "s/^/$driver /"
      done
    done
  done' | tee "$work/results" | sed 's/^/# /' >&2
go run ./bench table <"$work/results"
