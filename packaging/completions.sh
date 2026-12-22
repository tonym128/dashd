#!/bin/sh
# Writes the bash, zsh and fish completion scripts into the directory given,
# for goreleaser to package.
set -eu
out=$1
mkdir -p "$out"
for shell in bash zsh fish; do
  go run ./cmd/dashd completion "$shell" > "$out/dashd.$shell"
done
