#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PROTO_DIR="$REPO_ROOT/proto"
PB_DIR="$REPO_ROOT/pb"

command -v protoc >/dev/null 2>&1 || { echo "ERROR: protoc not found in PATH" >&2; exit 1; }
command -v protoc-gen-go >/dev/null 2>&1 || { echo "ERROR: protoc-gen-go not found in PATH" >&2; exit 1; }

protoc \
  --proto_path="$PROTO_DIR" \
  --go_out="$PB_DIR" \
  --go_opt=paths=source_relative \
  "$PROTO_DIR"/*.proto

echo "Generated pb/*.pb.go from $(ls "$PROTO_DIR"/*.proto | wc -l) proto files."
