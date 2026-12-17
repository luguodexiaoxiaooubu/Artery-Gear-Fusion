#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
Original APK Client Patcher for AGFNEW Community Server (GPL-3.0, pure source).

Transforms the user's own legitimately obtained original Artery Gear: Fusion
Android APK (e.g. official Bilibili `jdzjjb.apk`) into a community-server client
APK that supports:
  - PC Android emulators (10.0.2.2)
  - Same-device loopback servers (127.0.0.1)
  - Wi-Fi LAN / WAN / reverse-proxy community servers (interactive LanBridge dialog)

What it does (preserving original AndroidManifest.xml, resources.arsc, res/,
lib/, and ZIP_STORED alignment verbatim):
  1. Compiles open-source `LanBridge.java` + `LocalHttpProxy.java` into smali.
  2. Decompiles only `classes.dex` & `classes2.dex` via apktool (`--no-res --no-assets`).
  3. Rewrites official API/SDK origins in smali -> `http://127.0.0.1:40080`
     (routed dynamically by `LocalHttpProxy` to whichever server the user chooses).
  4. Hooks `HandleSDKActivity.onCreate` & `UnityPlayerActivity.onCreate`.
  5. Patches `assets/bin/Data/Managed/Metadata/global-metadata.dat` in-place (43 bytes).
  6. Patches `assets/Data/a9f71d2431db167b688e57bd012fb10a` (LuaServerConfig)
     and updates its MD5/size in `assets/files`.
  7. Patches `assets/JigsawData.json` payment endpoints -> `127.0.0.1:8080`.
  8. Repacks, zipaligns (`-p -f 4`), signs (auto-creating a local self-signed
     keystore if none is supplied), and verifies with `zipalign -c` + `apksigner verify`.

Requirements:
  - JDK 11+ (`java`, `javac`, `keytool`)
  - Android SDK build-tools (`d8`, `zipalign`, `apksigner`) + any `android.jar` platform
  - `apktool` JAR (`--apktool` or `APKTOOL_JAR` env or `tools/apktool*.jar`)
"""

from __future__ import annotations

import argparse
import glob
import hashlib
import os
import re
import shutil
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path
from typing import Dict, List, Optional, Tuple

TOOLS_DIR = Path(__file__).resolve().parent
BRIDGE_SRC_DIR = TOOLS_DIR / "wireless_apk_src"
LUA_XOR_KEY = bytes.fromhex("8967452301efcdab")

# Official Bilibili / AccessGames origins replaced in smali -> http://127.0.0.1:40080
OFFICIAL_SMALI_ORIGINS = [
    "https://l3-prod-bili-armorgirls-api.bilibiligame.net",
    "https://l2-prod-bili-armorgirls-api.bilibiligame.net",
    "https://l1-prod-bili-armorgirls-api.bilibiligame.net",
    "https://line3-sdkcenter-login.bilibiligame.net",
    "http://line3-sdkcenter-login.bilibiligame.net",
    "https://line3-sdk-center-login-sh.biligame.net",
    "http://line3-sdk-center-login-sh.biligame.net",
    "https://line3-sdk-app-api.biligame.net",
    "http://line3-sdk-app-api.biligame.net",
    "https://line1-sdk-app-api.biligame.net",
    "http://line1-sdk-app-api.biligame.net",
    "https://line3-realtime-api.biligame.net",
    "http://line3-realtime-api.biligame.net",
    "https://line1-realtime-api.biligame.net",
    "http://line1-realtime-api.biligame.net",
    "https://line3-sdk-svr-pay.biligame.net",
    "http://line3-sdk-svr-pay.biligame.net",
    "https://line3-sdk-pay-sh.biligame.net",
    "http://line3-sdk-pay-sh.biligame.net",
    "https://line3-pay.biligame.net",
    "http://line3-pay.biligame.net",
    "https://line1-log.biligame.net",
    "http://line1-game-box-api.biligame.com",
    "https://pinterface.biligame.net",
    "http://pinterface.biligame.net",
    "https://static.biligame.net",
    "http://static.biligame.net",
    "https://api.biligame.net",
    "http://api.biligame.net",
    "https://gameinfoc.biligame.net",
    "http://game-infoc.biligame.com",
    "https://p.biligame.com",
    "http://p.biligame.com",
    "http://wechat-h5.biligame.com",
    "https://passport.bilibili.com",
    "https://api.vc.bilibili.com",
    "https://api.bilibili.com",
    "http://api.bilibili.com",
    "https://app.bilibili.com",
    "https://game.bilibili.com",
    "https://www.bilibili.com",
    "http://d.bilibili.com",
    "https://bcut.bilibili.cn",
]

JIGSAW_DOMAINS = [
    "line3-sdk-svr-pay.biligame.net",
    "line3-sdk-pay-sh.biligame.net",
    "line3-pay.biligame.net",
    "pinterface.biligame.net",
    "p.biligame.com",
    "10.0.2.2:8080",
]

PATCHED_LUA_SERVER_CONFIG = """LuaServerConfig = {}
local deviceID = Define.SystemInfo.deviceUniqueIdentifier;
local deviceModel = Define.SystemInfo.deviceModel;
local deviceOS = Define.SystemInfo.operatingSystem
local resolution = tostring(UnityEngine.Screen.width) .. "*" .. tostring(UnityEngine.Screen.height)

if Define and Define.AppConst then
    Define.AppConst.DebugMode = true
end
if LuaFramework and LuaFramework.AppConst then
    LuaFramework.AppConst.DebugMode = true
end

-- Local proxy gateway (dynamically bridged by LanBridge / LocalHttpProxy)
LuaServerConfig.ApiUrls = { "http://127.0.0.1:40080" }
LuaServerConfig.GsServerUrls = { "http://127.0.0.1:40080" }

function LuaServerConfig.GetRealLoginData()
    local reallogin = {}
    reallogin.deviceID = tostring("Android_Simulator_"..deviceID)
    reallogin.deviceModel = deviceModel
    reallogin.deviceOS = "android"
    reallogin.resolution = resolution
    return reallogin
end

function LuaServerConfig.GetServerIndex()
    return 1
end

function LuaServerConfig.GetGMURL()
    return "http://127.0.0.1:40080"
end

function LuaServerConfig.AddApiInfo(_urls)
    LuaServerConfig.ApiUrls = { "http://127.0.0.1:40080" }
end
"""


def xor_lua(data: bytes) -> bytes:
    k = len(LUA_XOR_KEY)
    n = len(data)
    rep = (LUA_XOR_KEY * ((n // k) + 1))[:n]
    return bytes(a ^ b for a, b in zip(data, rep))


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(4 * 1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def run_checked(cmd: List[str], cwd: Optional[str] = None, env: Optional[Dict[str, str]] = None) -> subprocess.CompletedProcess:
    print("[CMD]", " ".join(cmd), flush=True)
    res = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True, encoding="utf-8", errors="replace")
    if res.returncode != 0:
        if res.stdout:
            print(res.stdout)
        if res.stderr:
            print(res.stderr)
        raise RuntimeError(f"Command failed (rc={res.returncode}): {cmd[0]}")
    return res


def _which_with_ext(name: str, extra_dirs: List[Path]) -> Optional[str]:
    exts = (".exe", ".bat", ".cmd", "") if os.name == "nt" else ("",)
    for d in extra_dirs:
        if not d.is_dir():
            continue
        for ext in exts:
            cand = d / (name + ext)
            if cand.is_file():
                return str(cand)
    return shutil.which(name)


def resolve_toolchain(apktool_arg: str, sdk_arg: str, jdk_arg: str, android_jar_arg: str = "") -> Dict[str, str]:
    # 1. JDK
    jdk_dirs: List[Path] = []
    for raw in (jdk_arg, os.environ.get("JAVA_HOME", "")):
        if raw:
            jdk_dirs.append(Path(raw) / "bin")
    if os.name == "nt":
        for pat in (
            r"C:\Program Files\Eclipse Adoptium\jdk*\bin",
            r"C:\Program Files\Java\jdk*\bin",
            r"C:\Program Files\Microsoft\jdk*\bin",
        ):
            jdk_dirs.extend(Path(p) for p in sorted(glob.glob(pat), reverse=True))
    java = _which_with_ext("java", jdk_dirs)
    javac = _which_with_ext("javac", jdk_dirs)
    keytool = _which_with_ext("keytool", jdk_dirs)
    if not (java and javac and keytool):
        raise RuntimeError("JDK tools (java/javac/keytool) not found. Install JDK 11+ and set JAVA_HOME or --jdk.")

    # 2. Android SDK build-tools & android.jar
    sdk_roots: List[Path] = []
    for raw in (sdk_arg, os.environ.get("ANDROID_HOME", ""), os.environ.get("ANDROID_SDK_ROOT", "")):
        if raw:
            sdk_roots.append(Path(raw))
    if os.name == "nt":
        local_app = os.environ.get("LOCALAPPDATA", "")
        if local_app:
            sdk_roots.append(Path(local_app) / "Android" / "Sdk")
        for drive in ("D:", "C:"):
            sdk_roots.extend(Path(p) for p in sorted(glob.glob(f"{drive}\\build-tools*"), reverse=True))
            sdk_roots.extend(Path(p) for p in sorted(glob.glob(f"{drive}\\Android\\Sdk"), reverse=True))
    else:
        sdk_roots.append(Path.home() / "Android" / "Sdk")
        sdk_roots.append(Path.home() / "Library" / "Android" / "sdk")

    bt_dirs: List[Path] = []
    platform_jars: List[Path] = []
    for root in sdk_roots:
        if not root.is_dir():
            continue
        if (root / "build-tools").is_dir():
            bt_dirs.extend(sorted((root / "build-tools").iterdir(), reverse=True))
        bt_dirs.append(root)
        for sub in sorted(root.glob("android-*"), reverse=True):
            if sub.is_dir():
                bt_dirs.append(sub)
        if (root / "platforms").is_dir():
            for plat in sorted((root / "platforms").iterdir(), reverse=True):
                jar = plat / "android.jar"
                if jar.is_file():
                    platform_jars.append(jar)
        for jar in sorted(root.glob("**/android.jar"), reverse=True):
            if jar.is_file():
                platform_jars.append(jar)

    d8 = _which_with_ext("d8", bt_dirs)
    zipalign = _which_with_ext("zipalign", bt_dirs)
    apksigner = _which_with_ext("apksigner", bt_dirs)
    android_jar = ""
    for cand in (android_jar_arg, os.environ.get("ANDROID_JAR", ""), str(platform_jars[0]) if platform_jars else ""):
        if cand and Path(cand).is_file():
            android_jar = str(Path(cand).resolve())
            break

    missing = [k for k, v in [("d8", d8), ("zipalign", zipalign), ("apksigner", apksigner), ("android.jar", android_jar)] if not v]
    if missing:
        raise RuntimeError(
            f"Android SDK tools missing: {', '.join(missing)}. "
            "Install Android SDK Build-Tools + one Android platform (android.jar) and set ANDROID_HOME or --android-sdk."
        )

    # 3. apktool.jar
    apktool_candidates: List[Path] = []
    if apktool_arg:
        apktool_candidates.append(Path(apktool_arg))
    if os.environ.get("APKTOOL_JAR"):
        apktool_candidates.append(Path(os.environ["APKTOOL_JAR"]))
    apktool_candidates.extend(sorted(TOOLS_DIR.glob("apktool*.jar"), reverse=True))
    apktool_jar = next((str(p) for p in apktool_candidates if p.is_file()), "")
    if not apktool_jar:
        raise RuntimeError(
            "apktool JAR not found. Download apktool (v2.9+/v3.x) from https://apktool.org "
            "and place it in tools/apktool.jar or pass --apktool <path>."
        )

    env_path = os.pathsep.join(
        [str(Path(javac).parent), str(Path(zipalign).parent), os.environ.get("PATH", "")]
    )
    return {
        "java": java,
        "javac": javac,
        "keytool": keytool,
        "d8": d8,
        "zipalign": zipalign,
        "apksigner": apksigner,
        "android_jar": android_jar,
        "apktool_jar": apktool_jar,
        "java_home": str(Path(javac).parent.parent),
        "path": env_path,
    }


def make_tool_env(tc: Dict[str, str]) -> Dict[str, str]:
    env = os.environ.copy()
    env["JAVA_HOME"] = tc["java_home"]
    env["PATH"] = tc["path"]
    return env


def ensure_keystore(tc: Dict[str, str], ks_path: Path, ks_alias: str, ks_pass: str) -> None:
    if ks_path.is_file():
        return
    ks_path.parent.mkdir(parents=True, exist_ok=True)
    print(f"[KEYSTORE] Generating self-signed local keystore: {ks_path}")
    run_checked(
        [
            tc["keytool"], "-genkeypair", "-v",
            "-keystore", str(ks_path),
            "-alias", ks_alias,
            "-keyalg", "RSA", "-keysize", "2048", "-validity", "10000",
            "-storepass", ks_pass, "-keypass", ks_pass,
            "-dname", "CN=AGFNEW Local, OU=CommunityServer, O=SelfHosted, L=Local, ST=Local, C=CN",
        ],
        env=make_tool_env(tc),
    )


def build_bridge_smali(work_dir: Path, tc: Dict[str, str]) -> Path:
    cls_dir = work_dir / "bridge_classes"
    dex_dir = work_dir / "bridge_dex"
    bridge_apk = work_dir / "bridge_only.apk"
    bridge_decoded = work_dir / "bridge_decoded"
    cls_dir.mkdir(parents=True, exist_ok=True)
    dex_dir.mkdir(parents=True, exist_ok=True)

    java_files = sorted(str(p) for p in BRIDGE_SRC_DIR.rglob("*.java"))
    if not java_files:
        raise RuntimeError(f"No Java bridge sources found under {BRIDGE_SRC_DIR}")

    env = make_tool_env(tc)
    run_checked(
        [tc["javac"], "--release", "8", "-encoding", "UTF-8", "-cp", tc["android_jar"], "-d", str(cls_dir)] + java_files,
        env=env,
    )

    pkg_dir = cls_dir / "go" / "OtakuGames" / "ArteryGear"
    target_classes = sorted(
        glob.glob(str(pkg_dir / "LanBridge*.class")) + glob.glob(str(pkg_dir / "LocalHttpProxy*.class"))
    )
    if not target_classes:
        raise RuntimeError("Compiled LanBridge/LocalHttpProxy classes not found")

    run_checked(
        [tc["d8"], "--min-api", "19", "--lib", tc["android_jar"], "--output", str(dex_dir)] + target_classes,
        env=env,
    )
    bridge_dex = dex_dir / "classes.dex"
    with zipfile.ZipFile(bridge_apk, "w", compression=zipfile.ZIP_STORED) as z:
        z.write(bridge_dex, "classes.dex")

    run_checked([tc["java"], "-jar", tc["apktool_jar"], "d", "-f", "--no-res", "-o", str(bridge_decoded), str(bridge_apk)], env=env)
    smali_out = bridge_decoded / "smali" / "go" / "OtakuGames" / "ArteryGear"
    if not smali_out.is_dir():
        raise RuntimeError(f"Missing decoded bridge smali dir: {smali_out}")
    return smali_out


def patch_smali_and_compile_dex(input_apk: Path, work_dir: Path, bridge_smali_dir: Path, tc: Dict[str, str]) -> Tuple[bytes, bytes]:
    decoded_dir = work_dir / "apk_decoded"
    rebuilt_apk = work_dir / "dex_only_rebuilt.apk"
    env = make_tool_env(tc)

    run_checked(
        [tc["java"], "-jar", tc["apktool_jar"], "d", "-f", "--no-res", "--no-assets", "-o", str(decoded_dir), str(input_apk)],
        env=env,
    )

    # 1. Rewrite official Bilibili/AccessGames origins (or legacy 10.0.2.2) -> http://127.0.0.1:40080
    replaced_files = 0
    replaced_hits = 0
    origins_sorted = sorted(OFFICIAL_SMALI_ORIGINS, key=len, reverse=True)
    for p in sorted(decoded_dir.glob("smali*/**/*.smali")):
        txt = p.read_text(encoding="utf-8", errors="ignore")
        new_txt = txt
        file_hits = 0
        for origin in origins_sorted:
            if origin in new_txt:
                cnt = new_txt.count(origin)
                new_txt = new_txt.replace(origin, "http://127.0.0.1:40080")
                file_hits += cnt
        if "10.0.2.2" in new_txt:
            cnt = new_txt.count("10.0.2.2")
            new_txt = new_txt.replace("10.0.2.2", "127.0.0.1")
            file_hits += cnt
        if file_hits > 0:
            p.write_text(new_txt, encoding="utf-8", newline="\n")
            replaced_files += 1
            replaced_hits += file_hits

    print(f"[SMALI] Rewrote {replaced_hits} endpoint URLs across {replaced_files} smali files -> http://127.0.0.1:40080", flush=True)
    if replaced_hits < 3:
        raise RuntimeError(f"Unexpectedly low URL replacement count in smali ({replaced_hits}); is this the right APK?")

    # 2. Hook HandleSDKActivity.onCreate -> LanBridge.startWithPrompt(this)
    handle_candidates = list(decoded_dir.glob("smali*/go/OtakuGames/ArteryGear/HandleSDKActivity.smali"))
    if not handle_candidates:
        raise RuntimeError("HandleSDKActivity.smali not found in decoded APK")
    handle_smali = handle_candidates[0]
    htxt = handle_smali.read_text(encoding="utf-8")
    old_call = "invoke-static {p0}, Lcom/SDK/SDKHelper;->initActivity(Lgo/OtakuGames/ArteryGear/HandleSDKActivity;)V"
    new_call = "invoke-static {p0}, Lgo/OtakuGames/ArteryGear/LanBridge;->startWithPrompt(Lgo/OtakuGames/ArteryGear/HandleSDKActivity;)V"
    if htxt.count(old_call) != 1:
        raise RuntimeError(f"Expected 1 SDKHelper.initActivity call in {handle_smali}, found {htxt.count(old_call)}")
    handle_smali.write_text(htxt.replace(old_call, new_call, 1), encoding="utf-8", newline="\n")

    # 3. Hook UnityPlayerActivity.onCreate -> LanBridge.ensureProxyOnly(this)
    unity_candidates = list(decoded_dir.glob("smali*/go/OtakuGames/ArteryGear/UnityPlayerActivity.smali"))
    if not unity_candidates:
        raise RuntimeError("UnityPlayerActivity.smali not found in decoded APK")
    unity_smali = unity_candidates[0]
    utxt = unity_smali.read_text(encoding="utf-8")
    anchor = "    invoke-static {p0}, Lcom/SDK/SDKHelper;->initUnityActivity(Lgo/OtakuGames/ArteryGear/UnityPlayerActivity;)V"
    hook_ins = "    invoke-static {p0}, Lgo/OtakuGames/ArteryGear/LanBridge;->ensureProxyOnly(Landroid/content/Context;)V\n\n" + anchor
    if utxt.count(anchor) != 1:
        raise RuntimeError(f"Expected 1 initUnityActivity call in {unity_smali}, found {utxt.count(anchor)}")
    unity_smali.write_text(utxt.replace(anchor, hook_ins, 1), encoding="utf-8", newline="\n")

    # 4. Copy compiled LanBridge + LocalHttpProxy smali into the same dex package dir
    dst_pkg = handle_smali.parent
    copied = 0
    for sf in sorted(bridge_smali_dir.glob("*.smali")):
        shutil.copy2(sf, dst_pkg / sf.name)
        copied += 1
    print(f"[SMALI] Injected {copied} LanBridge/LocalHttpProxy smali files into {dst_pkg.relative_to(decoded_dir)}", flush=True)

    # 5. Rebuild classes.dex + classes2.dex
    run_checked([tc["java"], "-jar", tc["apktool_jar"], "b", "-f", "-o", str(rebuilt_apk), str(decoded_dir)], env=env)
    with zipfile.ZipFile(rebuilt_apk, "r") as z:
        dex1 = z.read("classes.dex")
        dex2 = z.read("classes2.dex")
    print(f"[DEX] Rebuilt classes.dex ({len(dex1):,} B) + classes2.dex ({len(dex2):,} B)", flush=True)
    return dex1, dex2


def build_patched_assets(zin: zipfile.ZipFile) -> Dict[str, bytes]:
    overrides: Dict[str, bytes] = {}

    # 1. global-metadata.dat: exact 43-byte in-place replacement
    meta_rel = "assets/bin/Data/Managed/Metadata/global-metadata.dat"
    meta = zin.read(meta_rel)
    target_b = b"http://127.0.0.1:40080/api/get?d=000000000&"
    assert len(target_b) == 43
    replaced_meta = 0
    new_meta = meta
    for old_b in (
        b"http://devag2.accessgames.com:9090/api/get?",
        b"http://10.0.2.2:40080/api/get?d=0000000000&",
    ):
        assert len(old_b) == 43
        cnt = new_meta.count(old_b)
        if cnt > 0:
            new_meta = new_meta.replace(old_b, target_b)
            replaced_meta += cnt
    if replaced_meta == 0 and target_b not in new_meta:
        raise RuntimeError("Could not locate expected 43-byte api/get URL in global-metadata.dat")
    assert len(new_meta) == len(meta)
    overrides[meta_rel] = new_meta

    # 2. assets/Data/a9f71d2431db167b688e57bd012fb10a (LuaServerConfig) + assets/files
    lua_rel = "assets/Data/a9f71d2431db167b688e57bd012fb10a"
    new_lua_enc = xor_lua(PATCHED_LUA_SERVER_CONFIG.encode("utf-8"))
    new_lua_md5 = hashlib.md5(new_lua_enc).hexdigest()
    new_lua_len = len(new_lua_enc)
    overrides[lua_rel] = new_lua_enc

    af_lines = zin.read("assets/files").decode("utf-8").splitlines(keepends=True)
    updated_af: List[str] = []
    found_af = False
    for line in af_lines:
        if line.startswith("Data/a9f71d2431db167b688e57bd012fb10a|"):
            eol = "\r\r\n" if line.endswith("\r\r\n") else ("\r\n" if line.endswith("\r\n") else "\n")
            updated_af.append(f"Data/a9f71d2431db167b688e57bd012fb10a|{new_lua_md5}|{new_lua_len}{eol}")
            found_af = True
        else:
            updated_af.append(line)
    if not found_af:
        raise RuntimeError("Missing Data/a9f71d2431db167b688e57bd012fb10a line in assets/files")
    overrides["assets/files"] = "".join(updated_af).encode("utf-8")

    # 3. assets/JigsawData.json (if present)
    if "assets/JigsawData.json" in zin.namelist():
        jigsaw = zin.read("assets/JigsawData.json").decode("utf-8", errors="ignore")
        for dom in JIGSAW_DOMAINS:
            jigsaw = jigsaw.replace(dom, "127.0.0.1:8080")
        overrides["assets/JigsawData.json"] = jigsaw.encode("utf-8")

    print(
        f"[ASSETS] global-metadata.dat ({replaced_meta} patches), "
        f"LuaServerConfig (md5={new_lua_md5}, {new_lua_len} B), JigsawData.json OK",
        flush=True,
    )
    return overrides


def repack_align_sign(
    input_apk: Path,
    work_dir: Path,
    out_apk: Path,
    dex1: bytes,
    dex2: bytes,
    asset_overrides: Dict[str, bytes],
    ks_path: Path,
    ks_alias: str,
    ks_pass: str,
    tc: Dict[str, str],
) -> None:
    unsigned_apk = work_dir / "unsigned.apk"
    aligned_apk = work_dir / "aligned.apk"
    all_overrides = dict(asset_overrides)
    all_overrides["classes.dex"] = dex1
    all_overrides["classes2.dex"] = dex2

    print(f"[REPACK] Repacking {input_apk.name} -> {unsigned_apk.name} ...", flush=True)
    with zipfile.ZipFile(input_apk, "r") as zin, zipfile.ZipFile(unsigned_apk, "w", allowZip64=True) as zout:
        for item in zin.infolist():
            name = item.filename
            if name.startswith("META-INF/") and (
                name.endswith(".SF") or name.endswith(".RSA") or name.endswith(".DSA")
                or name.endswith(".EC") or name == "META-INF/MANIFEST.MF"
            ):
                continue
            new_info = zipfile.ZipInfo(name)
            new_info.date_time = item.date_time
            new_info.compress_type = item.compress_type
            new_info.external_attr = item.external_attr
            new_info.flag_bits = item.flag_bits & ~0x08
            if name in all_overrides:
                zout.writestr(new_info, all_overrides[name], compress_type=item.compress_type)
            else:
                zout.writestr(new_info, zin.read(name), compress_type=item.compress_type)

    env = make_tool_env(tc)
    run_checked([tc["zipalign"], "-p", "-f", "4", str(unsigned_apk), str(aligned_apk)], env=env)
    run_checked([tc["zipalign"], "-c", "-p", "4", str(aligned_apk)], env=env)

    out_apk.parent.mkdir(parents=True, exist_ok=True)
    run_checked(
        [
            tc["apksigner"], "sign",
            "--ks", str(ks_path),
            "--ks-key-alias", ks_alias,
            "--ks-pass", f"pass:{ks_pass}",
            "--key-pass", f"pass:{ks_pass}",
            "--v1-signing-enabled", "true",
            "--v2-signing-enabled", "true",
            "--v3-signing-enabled", "true",
            "--out", str(out_apk),
            str(aligned_apk),
        ],
        env=env,
    )
    run_checked([tc["apksigner"], "verify", "--verbose", str(out_apk)], env=env)


def main() -> int:
    ap = argparse.ArgumentParser(
        description="Patch an original Artery Gear: Fusion APK to connect to your self-hosted AGFNEW server."
    )
    ap.add_argument("--apk", required=True, help="Path to the original game APK (e.g. jdzjjb.apk)")
    ap.add_argument("--out", default="agf_community_client.apk", help="Output patched APK path")
    ap.add_argument("--apktool", default="", help="Path to apktool JAR (optional if in tools/ or APKTOOL_JAR)")
    ap.add_argument("--android-sdk", default="", help="Path to Android SDK root (optional if ANDROID_HOME is set)")
    ap.add_argument("--android-jar", default="", help="Explicit path to android.jar (optional if ANDROID_HOME/ANDROID_JAR is set)")
    ap.add_argument("--jdk", default="", help="Path to JDK root (optional if JAVA_HOME/PATH is set)")
    ap.add_argument("--keystore", default="", help="Signing keystore path (auto-generated if omitted)")
    ap.add_argument("--ks-alias", default="agf", help="Keystore key alias (default: agf)")
    ap.add_argument("--ks-pass", default="agf123456", help="Keystore password (default: agf123456)")
    args = ap.parse_args()

    input_apk = Path(args.apk).resolve()
    if not input_apk.is_file():
        print(f"ERROR: Input APK not found: {input_apk}", file=sys.stderr)
        return 1
    out_apk = Path(args.out).resolve()

    tc = resolve_toolchain(args.apktool, args.android_sdk, args.jdk, args.android_jar)
    ks_path = Path(args.keystore).resolve() if args.keystore else (out_apk.parent / "agf_local_signing.keystore")
    ensure_keystore(tc, ks_path, args.ks_alias, args.ks_pass)

    with tempfile.TemporaryDirectory(prefix="agf_apk_patch_") as tmp:
        work_dir = Path(tmp)
        bridge_smali = build_bridge_smali(work_dir, tc)
        dex1, dex2 = patch_smali_and_compile_dex(input_apk, work_dir, bridge_smali, tc)
        with zipfile.ZipFile(input_apk, "r") as zin:
            asset_overrides = build_patched_assets(zin)
        repack_align_sign(input_apk, work_dir, out_apk, dex1, dex2, asset_overrides, ks_path, args.ks_alias, args.ks_pass, tc)

    size_mb = out_apk.stat().st_size / (1024 * 1024)
    print(f"\nSUCCESS! Patched APK ready: {out_apk} ({size_mb:.1f} MB)")
    print(f"SHA256: {sha256_file(out_apk)}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
