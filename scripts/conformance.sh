#!/usr/bin/env bash
# Puts every example through the same checks, against the real providers:
#
#   1. generate it, and have terraform judge the formatting
#   2. check it against the provider and module schemas
#   3. check it with terraform validate
#   4. import the result, generate again, and expect the same files
#
# Nothing here, or in the program, may depend on which provider an example uses.
# Providers and modules are downloaded on the first run, a gigabyte or two in all.
#
#   scripts/conformance.sh                     all examples
#   scripts/conformance.sh azure-linux-vm      only this one
set -euo pipefail
cd "$(dirname "$0")/.."

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
go build -o "$work/vishwakarma" ./cmd/vishwakarma
vishwakarma="$work/vishwakarma"

if [ $# -eq 0 ]; then
  for path in examples/*.json; do set -- "$@" "$(basename "$path" .json)"; done
fi

for example in "$@"; do
  echo "== $example"
  graph="examples/$example.json" first="$work/$example" again="$work/$example-again"
  mkdir "$first" "$again"
  # Local modules are found next to the files that use them.
  cp -R examples/modules "$first/modules"
  cp -R examples/modules "$again/modules"

  "$vishwakarma" schema fetch --quiet --graph "$graph"
  "$vishwakarma" export --graph "$graph" --out "$first"
  terraform fmt -check -diff "$first"
  "$vishwakarma" validate --graph "$graph"
  "$vishwakarma" validate --graph "$graph" --terraform
  "$vishwakarma" import --dir "$first" --out "$again/project.json"
  "$vishwakarma" export --graph "$again/project.json" --out "$again"
  diff -r -x .vishwakarma-export.json -x project.json "$first" "$again"
done
echo "all examples conform"
