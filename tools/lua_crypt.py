#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
Client Lua Hotfix XOR Encrypt / Decrypt, Batch Dump & CDN Manifest Helper (GPL-3.0).

Artery Gear: Fusion encrypts client Lua scripts under `files/ag_game/Data/`
using a repeating 8-byte XOR key. This tool lets community developers:
  - `dec`:      decrypt a single Data/<hash> file to readable Lua
  - `enc`:      encrypt an edited Lua file back into Data/<hash>, optionally
                updating `files/ag_game/files` (MD5/size) and bumping `version`
  - `dump-all`: batch-decrypt all Lua scripts from a `Data/` directory (or APK),
                automatically naming files by their declared module/table name
                and writing `_index.json` (`name -> hash`) for quick lookup
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
import zipfile
from pathlib import Path
from typing import Dict, Optional, Tuple

LUA_XOR_KEY = bytes.fromhex("8967452301efcdab")

MODULE_PATTERNS = [
    re.compile(r"^\s*(?:local\s+)?([A-Za-z_][A-Za-z0-9_]*_Xls(?:_\d+)?)\s*=\s*\{\}", re.M),
    re.compile(r"^\s*(?:local\s+)?([A-Za-z_][A-Za-z0-9_]+)\s*=\s*(?:class\(|BaseClass\(|\{\})", re.M),
    re.compile(r"^\s*function\s+([A-Za-z_][A-Za-z0-9_]+)[.:]", re.M),
]


def xor_bytes(data: bytes) -> bytes:
    if not data:
        return b""
    k = len(LUA_XOR_KEY)
    n = len(data)
    rep = (LUA_XOR_KEY * ((n // k) + 1))[:n]
    return bytes(a ^ b for a, b in zip(data, rep))


def is_probably_lua(dec: bytes) -> bool:
    if not dec:
        return False
    head = dec[:400]
    printable = sum(1 for b in head if 9 <= b <= 13 or 32 <= b <= 126 or b >= 128)
    if printable / max(1, len(head)) <= 0.92:
        return False
    sample = dec[:200000]
    return (
        b"function " in sample
        or b"local " in sample
        or b".xls=" in sample
        or dec.lstrip()[:2] == b"--"
    )


def guess_lua_name(dec: bytes, fallback_hash: str) -> str:
    txt = dec[:8192].decode("utf-8", errors="ignore")
    for pat in MODULE_PATTERNS:
        m = pat.search(txt)
        if m:
            name = m.group(1)
            if len(name) >= 3 and name not in ("self", "this", "data", "temp", "list", "info"):
                return f"{name}.lua"
    return f"{fallback_hash}.lua"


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


def cmd_single(mode: str, src: Path, dst: Path, manifest: str, bump_ver: str) -> int:
    raw = src.read_bytes()
    out = xor_bytes(raw)
    dst.parent.mkdir(parents=True, exist_ok=True)
    dst.write_bytes(out)
    md5_hex = hashlib.md5(out).hexdigest()
    print(f"{mode}: {src} ({len(raw)} B) -> {dst} ({len(out)} B, md5={md5_hex})")

    if mode == "enc" and manifest:
        mpath = Path(manifest)
        rel = f"Data/{dst.name}"
        existed = update_files_manifest(mpath, rel, md5_hex, len(out))
        print(f"manifest: {'updated' if existed else 'appended'} {rel} in {mpath}")

    if mode == "enc" and bump_ver:
        vpath = Path(bump_ver)
        cur = int(vpath.read_text(encoding="utf-8").strip())
        nxt = cur + 1
        vpath.write_text(f"{nxt}\n", encoding="utf-8")
        print(f"version: bumped {cur} -> {nxt} in {vpath}")
    return 0


def cmd_dump_all(src: Path, out_dir: Path, apk: Optional[Path]) -> int:
    out_dir.mkdir(parents=True, exist_ok=True)
    blobs: Dict[str, Tuple[bytes, str]] = {}

    if apk is not None and apk.is_file():
        with zipfile.ZipFile(apk, "r") as zf:
            for info in zf.infolist():
                if info.filename.startswith("assets/Data/") and not info.is_dir():
                    h = Path(info.filename).name
                    blobs[h] = (zf.read(info.filename), "apk")

    if src.is_dir():
        data_dir = src / "Data" if (src / "Data").is_dir() else src
        for p in sorted(data_dir.iterdir()):
            if p.is_file():
                blobs[p.name] = (p.read_bytes(), "hotfix")
    elif src.is_file() and src.suffix.lower() == ".apk":
        with zipfile.ZipFile(src, "r") as zf:
            for info in zf.infolist():
                if info.filename.startswith("assets/Data/") and not info.is_dir():
                    h = Path(info.filename).name
                    blobs[h] = (zf.read(info.filename), "apk")

    used_names: Dict[str, int] = {}
    index: Dict[str, Dict[str, object]] = {}
    lua_cnt = 0
    skip_cnt = 0

    for h, (raw, origin) in sorted(blobs.items()):
        dec = xor_bytes(raw)
        if not is_probably_lua(dec):
            skip_cnt += 1
            continue
        base_name = guess_lua_name(dec, h)
        if base_name in used_names:
            stem = base_name[:-4]
            out_name = f"{stem}__{h[:8]}.lua"
        else:
            used_names[base_name] = 1
            out_name = base_name
        (out_dir / out_name).write_bytes(dec)
        index[out_name] = {"hash": h, "size": len(raw), "source": origin}
        lua_cnt += 1

    (out_dir / "_index.json").write_text(
        json.dumps(index, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    print(f"dump-all: decrypted {lua_cnt} Lua files (skipped {skip_cnt} non-Lua) -> {out_dir}")
    print(f"dump-all: wrote module-to-hash index -> {out_dir / '_index.json'}")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description="XOR encrypt/decrypt/dump client Lua hotfix files.")
    ap.add_argument("mode", choices=["dec", "enc", "dump-all"], help="dec / enc single file, or dump-all directory/APK")
    ap.add_argument("src", help="Input file (dec/enc) or Data directory / files/ag_game / APK (dump-all)")
    ap.add_argument("dst", help="Output file (dec/enc) or output directory (dump-all)")
    ap.add_argument("--apk", default="", help="Optional base APK to merge under hotfix Data/ (dump-all mode)")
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

    if args.mode == "dump-all":
        return cmd_dump_all(Path(args.src), Path(args.dst), Path(args.apk) if args.apk else None)
    return cmd_single(args.mode, Path(args.src), Path(args.dst), args.update_manifest, args.bump_version)


if __name__ == "__main__":
    raise SystemExit(main())
