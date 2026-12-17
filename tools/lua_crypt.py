#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
Client Lua Hotfix XOR Encrypt / Decrypt & CDN Manifest Helper (GPL-3.0).

Artery Gear: Fusion encrypts client Lua scripts under `files/ag_game/Data/`
using a repeating 8-byte XOR key. This tool lets developers:
  - decrypt a single Data/<hash> file to readable Lua
  - encrypt an edited Lua file back into Data/<hash>
  - update the corresponding MD5 + size entry in `files/ag_game/files`
    and optionally bump `files/ag_game/version`
"""

from __future__ import annotations

import argparse
import hashlib
import sys
from pathlib import Path

LUA_XOR_KEY = bytes.fromhex("8967452301efcdab")


def xor_bytes(data: bytes) -> bytes:
    if not data:
        return b""
    k = len(LUA_XOR_KEY)
    n = len(data)
    rep = (LUA_XOR_KEY * ((n // k) + 1))[:n]
    return bytes(a ^ b for a, b in zip(data, rep))


def update_files_manifest(manifest_path: Path, rel_entry: str, md5_hex: str, size: int) -> bool:
    """Update or append a `Data/<hash>|<md5>|<size>` line in `files/ag_game/files`."""
    lines = manifest_path.read_text(encoding="utf-8", errors="ignore").splitlines(keepends=True)
    target_bare = rel_entry.lstrip("/")
    updated = []
    found = False
    for line in lines:
        stripped = line.strip()
        if not stripped or "|" not in stripped:
            updated.append(line)
            continue
        parts = stripped.split("|")
        lhs = parts[0].lstrip("/")
        if lhs == target_bare:
            eol = "\r\n" if line.endswith("\r\n") else "\n"
            if len(parts) >= 4:
                updated.append(f"{parts[0]}|{md5_hex}|{size}|{parts[3]}{eol}")
            else:
                updated.append(f"{parts[0]}|{md5_hex}|{size}{eol}")
            found = True
        else:
            updated.append(line)
    if not found:
        updated.append(f"/{target_bare}|{md5_hex}|{size}|{target_bare}\n")
    manifest_path.write_text("".join(updated), encoding="utf-8")
    return found


def main() -> int:
    ap = argparse.ArgumentParser(description="XOR encrypt/decrypt client Lua hotfix files.")
    ap.add_argument("mode", choices=["dec", "enc"], help="dec = decrypt to plaintext Lua, enc = encrypt for client Data/")
    ap.add_argument("src", help="Input file path")
    ap.add_argument("dst", help="Output file path")
    ap.add_argument(
        "--update-manifest",
        default="",
        help="Optional path to files/ag_game/files to update MD5 and byte size (enc mode)",
    )
    ap.add_argument(
        "--bump-version",
        default="",
        help="Optional path to files/ag_game/version to increment by +1 (enc mode)",
    )
    args = ap.parse_args()

    src_path = Path(args.src)
    dst_path = Path(args.dst)
    raw = src_path.read_bytes()
    out = xor_bytes(raw)
    dst_path.parent.mkdir(parents=True, exist_ok=True)
    dst_path.write_bytes(out)
    md5_hex = hashlib.md5(out).hexdigest()
    print(f"{args.mode}: {src_path} ({len(raw)} B) -> {dst_path} ({len(out)} B, md5={md5_hex})")

    if args.mode == "enc" and args.update_manifest:
        mpath = Path(args.update_manifest)
        rel = f"Data/{dst_path.name}"
        existed = update_files_manifest(mpath, rel, md5_hex, len(out))
        print(f"manifest: {'updated' if existed else 'appended'} {rel} in {mpath}")

    if args.mode == "enc" and args.bump_version:
        vpath = Path(args.bump_version)
        cur = int(vpath.read_text(encoding="utf-8").strip())
        nxt = cur + 1
        vpath.write_text(f"{nxt}\n", encoding="utf-8")
        print(f"version: bumped {cur} -> {nxt} in {vpath}")

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
