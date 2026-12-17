#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
BYOD Game Data Extractor for AGFNEW Server (GPL-3.0, pure source).

Extracts server-required config tables directly from the user's own legitimately
obtained original Artery Gear: Fusion Android APK (and optional updated client
hotfix directory `files/ag_game/`), producing:
  - <out>/data/config/*_Xls.json          (losslessly parsed from Lua Excel tables)
  - <out>/data/config/*_Xls.lua           (runtime Lua tables used directly by server)
  - <out>/data/config/generated/*.json.gz (all 10 external derived tables)
  - <out>/cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/version
  - <out>/data/gm/icons.zip               (optional, with --extract-icons)

No copyrighted game assets, tables, or binaries are bundled in this script.
"""

from __future__ import annotations

import argparse
import gzip
import json
import os
import re
import sys
import time
import zipfile
from pathlib import Path
from typing import Any, Dict, Iterable, List, Optional, Sequence, Tuple

LUA_XOR_KEY = bytes.fromhex("8967452301efcdab")

# Runtime Lua tables that the Go server reads directly as .lua files.
RUNTIME_LUA_TABLES = {
    "GoodsData_Xls",
    "GuildconfigData_Xls",
    "GuildsigninData_Xls",
    "I18nData_Xls",
    "I18nData_Xls_1",
    "I18nData_Xls_2",
    "I18nData_Xls_3",
    "I18nData_Xls_4",
    "MazeData_Xls",
    "MazegroupData_Xls",
    "MonthcardData_Xls",
    "NinetaskData_Xls",
    "PaymentData_Xls",
    "PlayerlevelData_Xls",
    "RoguechapterData_Xls",
    "RoguecodexrewardData_Xls",
    "RogueconfigData_Xls",
    "RogueeventData_Xls",
    "RogueeventgroupData_Xls",
    "RoguenodeData_Xls",
    "RoguepointData_Xls",
    "RoguesectionData_Xls",
    "RogueskillgroupData_Xls",
    "RoguesupportagData_Xls",
    "RogueuniqueincreaseData_Xls",
    "StepgachamileData_Xls",
    "TimeeventbossbattleData_Xls",
    "TimeeventbossbattlegroupData_Xls",
    "TimeeventfashionData_Xls",
    "TimeeventfashionchapterData_Xls",
    "TimeeventspireData_Xls",
    "TimeeventspiregroupData_Xls",
}

# JSON tables loaded by server/config (and GM/tools).
SERVER_JSON_TABLES = {
    "ActivitytaskData_Xls",
    "AgheartData_Xls",
    "AglevelData_Xls",
    "AgrankData_Xls",
    "AgstarData_Xls",
    "AgupconfData_Xls",
    "AlchemyexploreData_Xls",
    "ArenaData_Xls",
    "ArenamaderobotData_Xls",
    "ArenarobotData_Xls",
    "ArenaseasonData_Xls",
    "ArmorgirlData_Xls",
    "ArmorgirlData_Xls_1",
    "AwakeData_Xls",
    "BattleData_Xls",
    "BattleData_Xls_1",
    "BattlepassnewData_Xls",
    "BattlepassnewgroupData_Xls",
    "BattlepassnewlevelData_Xls",
    "BattlepassnewtaskData_Xls",
    "BuffeffectData_Xls",
    "BuffseverData_Xls",
    "BuffstateData_Xls",
    "CardpoolData_Xls",
    "CatballproblemData_Xls",
    "CatballproblemagData_Xls",
    "CatballproblemequipData_Xls",
    "CatballproblemgroupData_Xls",
    "CatballproblemstrengthData_Xls",
    "CatfactorylevelData_Xls",
    "ChapterData_Xls",
    "ChapterchestData_Xls",
    "CharactertaskData_Xls",
    "CharactertaskmainData_Xls",
    "CombatdiceData_Xls",
    "CombatdiceData_Xls_1",
    "CombatsectionconfigData_Xls",
    "CounterfeitcopiesData_Xls",
    "CounterfeitcopiesgroupData_Xls",
    "CustommadeagData_Xls",
    "CustommadebattleData_Xls",
    "DailypackData_Xls",
    "DarkareaData_Xls",
    "DarkareagroupData_Xls",
    "EnemyData_Xls",
    "EnemyData_Xls_1",
    "EnemyData_Xls_2",
    "EnemyData_Xls_3",
    "EnemyData_Xls_4",
    "EnemywaveData_Xls",
    "EnemywaveData_Xls_1",
    "EquipextrapropData_Xls",
    "EquipfusionData_Xls",
    "EquiplevelData_Xls",
    "EquiplistData_Xls",
    "EquipmakeData_Xls",
    "EquipremouldcostData_Xls",
    "EquipremouldenergyData_Xls",
    "EquipremouldlockcostData_Xls",
    "EquipremouldminvalueData_Xls",
    "EquipresearchData_Xls",
    "EquipresearchlvData_Xls",
    "EquipsuitData_Xls",
    "EventgoodsData_Xls",
    "EventpassData_Xls",
    "EventpassgroupData_Xls",
    "EventpasslevelData_Xls",
    "EventquestData_Xls",
    "EventquestgroupData_Xls",
    "EventrandompoolData_Xls",
    "EventrandompoolgroupData_Xls",
    "EventstoreData_Xls",
    "EventtaskData_Xls",
    "EventtaskgroupData_Xls",
    "ExclusiveweaponData_Xls",
    "ExclusiveweaponlevellinkData_Xls",
    "ExclusiveweaponlevelunlockData_Xls",
    "ExpeditionareaData_Xls",
    "ExpeditionlevelData_Xls",
    "ExpeditionmissionData_Xls",
    "ExpeditionslotData_Xls",
    "ExperienceData_Xls",
    "ExperiencetaskData_Xls",
    "ExtrapropdisassembleData_Xls",
    "ExtrapropupcostData_Xls",
    "FunctionopenData_Xls",
    "FurnituresuitsData_Xls",
    "GeneratorData_Xls",
    "GoodsData_Xls",
    "GuildbuildData_Xls",
    "HandbookentryData_Xls",
    "HomecomfortableData_Xls",
    "HomeeventData_Xls",
    "HomeroomData_Xls",
    "HomeroompointData_Xls",
    "HomeshiplevelData_Xls",
    "IntensifystoneData_Xls",
    "ItemcostData_Xls",
    "ItemcostData_Xls_1",
    "ItemcostData_Xls_2",
    "ItemlistData_Xls",
    "ItemshowData_Xls",
    "ItemshowData_Xls_1",
    "MailData_Xls",
    "MapData_Xls",
    "MapeventData_Xls",
    "MaterialData_Xls",
    "MaterialgroupData_Xls",
    "NinetaskData_Xls",
    "NinetaskgroupData_Xls",
    "NinetasklibraryData_Xls",
    "OathlevelData_Xls",
    "OathpropbuffData_Xls",
    "OathripplelevelData_Xls",
    "OathripplepoolData_Xls",
    "PrestigeData_Xls",
    "PrestigebuffData_Xls",
    "PromotionconfigData_Xls",
    "RealtimearenaseasonData_Xls",
    "ResourceshiplevelData_Xls",
    "RewardpoolData_Xls",
    "RoguechapterData_Xls",
    "RoguenodeData_Xls",
    "RoguepointData_Xls",
    "RoguesectionData_Xls",
    "SectionData_Xls",
    "SectionData_Xls_1",
    "SectionstarData_Xls",
    "ShowagData_Xls",
    "ShowenemyData_Xls",
    "SigninData_Xls",
    "SigninrewardData_Xls",
    "SigninshowData_Xls",
    "SkillbranchData_Xls",
    "SkillintensifyreturnData_Xls",
    "SkilloverviewData_Xls",
    "SkilloverviewData_Xls_1",
    "SkilloverviewData_Xls_2",
    "SkillshowData_Xls",
    "SkillsumData_Xls",
    "SpecialgoodsData_Xls",
    "SpireData_Xls",
    "SpiregroupData_Xls",
    "SpirelimitData_Xls",
    "StoreData_Xls",
    "StorelimitData_Xls",
    "SupercatballlevelData_Xls",
    "SupercatballlistData_Xls",
    "SupercatballmainpropData_Xls",
    "SupercatballstarData_Xls",
    "SupportagData_Xls",
    "SupportassistagData_Xls",
    "SupportfirepoweragData_Xls",
    "SupportfloatingagData_Xls",
    "SystemconfigData_Xls",
    "TaskData_Xls",
    "TechtreeData_Xls",
    "TechtreenodeData_Xls",
    "TechtreestarrewardData_Xls",
    "TimeeventData_Xls",
    "TimeeventchapterData_Xls",
    "TimeeventpointrankData_Xls",
    "TimeeventrewardtreenodesData_Xls",
    "TimeeventsectionData_Xls",
    "TimeeventticketbossbattleData_Xls",
    "TimeeventticketbossgroupData_Xls",
    "TimeeventunchainedsectionData_Xls",
    "TimeeventunchainedsectiongroupData_Xls",
    "TimeevntsubData_Xls",
    "WeeklybossData_Xls",
    "WeeklybossgroupData_Xls",
    "WeeklybossrecommendData_Xls",
    "WorldbossdataData_Xls",
    "WorldbosslevelData_Xls",
    "WorldbossrankrewardData_Xls",
    "WorldbossseasonData_Xls",
    "WorldbossseasonrewardData_Xls",
    "WorldbossteamopenData_Xls",
}

# Named currency IDs stored in dedicated protobuf fields (excluded from ExtraCurrencyIDs).
NAMED_CURRENCY_IDS = {
    1001, 1002, 1003, 1004, 1009, 1018, 1020, 1023, 1072, 1601, 1603, 1701, 1997
}

# ---------------------------------------------------------------------------
# XOR decryption & lossless Lua table parser
# ---------------------------------------------------------------------------

def xor_lua_bytes(data: bytes) -> bytes:
    if not data:
        return b""
    k = len(LUA_XOR_KEY)
    # Fast bytearray XOR using sliced repetition
    n = len(data)
    key_rep = (LUA_XOR_KEY * ((n // k) + 1))[:n]
    return bytes(a ^ b for a, b in zip(data, key_rep))


XLS_HEADER_RE = re.compile(r"(?:local\s+)?([A-Za-z0-9_]+_Xls(?:_\d+)?)\s*=\s*\{\}")
ROW_LINE_RE = re.compile(r'^\["([^"]+)"\]=(\{.*\}),?\s*$')


class LuaTableParser:
    __slots__ = ("s", "i", "n")

    def __init__(self, s: str):
        self.s = s
        self.i = 0
        self.n = len(s)

    def ws(self) -> None:
        s, i, n = self.s, self.i, self.n
        while i < n and s[i] in " \t\r\n":
            i += 1
        self.i = i

    def value(self) -> Any:
        self.ws()
        if self.i >= self.n:
            return None
        c = self.s[self.i]
        if c == "{":
            return self.table()
        if c == '"' or c == "'":
            return self.string()
        return self.atom()

    def string(self) -> str:
        s, n = self.s, self.n
        q = s[self.i]
        i = self.i + 1
        out: List[str] = []
        while i < n:
            ch = s[i]
            if ch == "\\":
                if i + 1 >= n:
                    break
                nxt = s[i + 1]
                mapping = {"n": "\n", "t": "\t", "r": "\r", '"': '"', "'": "'", "\\": "\\"}
                out.append(mapping.get(nxt, nxt))
                i += 2
                continue
            if ch == q:
                i += 1
                break
            out.append(ch)
            i += 1
        self.i = i
        return "".join(out)

    def atom(self) -> Any:
        s, n = self.s, self.n
        start = self.i
        i = start
        while i < n and s[i] not in ",}]":
            i += 1
        self.i = i
        tok = s[start:i].strip()
        if tok == "true":
            return True
        if tok == "false":
            return False
        if tok in ("nil", ""):
            return None
        try:
            if tok.lstrip("-").isdigit():
                return int(tok)
            return float(tok)
        except ValueError:
            return tok

    def table(self) -> Any:
        s, n = self.s, self.n
        self.i += 1  # skip '{'
        arr: List[Any] = []
        obj: Dict[str, Any] = {}
        while True:
            self.ws()
            if self.i >= n:
                break
            ch = s[self.i]
            if ch == "}":
                self.i += 1
                break
            if ch == ",":
                self.i += 1
                continue
            if ch == "[":
                self.i += 1
                self.ws()
                if self.i < n and s[self.i] in "\"'":
                    key = self.string()
                else:
                    key = self.atom()
                self.ws()
                if self.i < n and s[self.i] == "]":
                    self.i += 1
                self.ws()
                if self.i < n and s[self.i] == "=":
                    self.i += 1
                    obj[str(key)] = self.value()
                else:
                    arr.append(key)
                continue
            # Check ident = value
            save = self.i
            if ch.isalpha() or ch == "_":
                j = save + 1
                while j < n and (s[j].isalnum() or s[j] == "_"):
                    j += 1
                k = j
                while k < n and s[k] in " \t":
                    k += 1
                if k < n and s[k] == "=":
                    key_name = s[save:j]
                    self.i = k + 1
                    obj[key_name] = self.value()
                    continue
            self.i = save
            arr.append(self.value())
        if arr and not obj:
            return arr
        if arr and obj:
            obj["_arr"] = arr
            return obj
        if not obj:
            return None
        return obj


def parse_lua_xls_text(text: str) -> Dict[str, Any]:
    out: Dict[str, Any] = {}
    for line in text.splitlines():
        m = ROW_LINE_RE.match(line)
        if not m:
            continue
        key, body = m.group(1), m.group(2)
        try:
            p = LuaTableParser(body)
            val = p.value()
            out[key] = val if isinstance(val, dict) else {}
        except Exception:
            continue
    return out


# ---------------------------------------------------------------------------
# Typed extraction helpers
# ---------------------------------------------------------------------------

def as_int(v: Any, default: int = 0) -> int:
    if v is None or isinstance(v, bool):
        return default
    if isinstance(v, (int, float)):
        return int(v)
    if isinstance(v, str):
        s = v.strip()
        if not s:
            return default
        try:
            return int(float(s))
        except ValueError:
            return default
    return default


def as_float(v: Any, default: float = 0.0) -> float:
    if v is None or isinstance(v, bool):
        return default
    if isinstance(v, (int, float)):
        return float(v)
    if isinstance(v, str):
        try:
            return float(v.strip())
        except ValueError:
            return default
    return default


def as_str(v: Any, default: str = "") -> str:
    if v is None:
        return default
    return str(v)


def as_int_list(v: Any) -> Optional[List[int]]:
    if not isinstance(v, list) or not v:
        return None
    res = [as_int(x) for x in v]
    return res if res else None


def as_str_list(v: Any) -> Optional[List[str]]:
    if not isinstance(v, list) or not v:
        return None
    res = [as_str(x) for x in v]
    return res if res else None


def sorted_rows(tbl: Dict[str, Any]) -> List[Tuple[int, Dict[str, Any]]]:
    items: List[Tuple[int, Dict[str, Any]]] = []
    for k, row in tbl.items():
        if not isinstance(row, dict):
            continue
        rid = as_int(row.get("id", k))
        items.append((rid, row))
    items.sort(key=lambda x: x[0])
    return items


def parse_reward_pairs(raw: Any, id_keys=("itemid", "itemId", "ItemId", "id"), cnt_keys=("rewardnum", "costnum", "num", "count", "Count")) -> Optional[List[Dict[str, int]]]:
    if not isinstance(raw, list) or not raw:
        return None
    out: List[Dict[str, int]] = []
    for item in raw:
        if isinstance(item, dict):
            iid = 0
            for ik in id_keys:
                if ik in item:
                    iid = as_int(item[ik])
                    break
            cnt = 0
            for ck in cnt_keys:
                if ck in item:
                    cnt = as_int(item[ck])
                    break
            if iid > 0:
                out.append({"ItemID": iid, "Count": cnt})
    return out if out else None


def parse_reward_num_pairs(raw: Any, id_keys=("itemid", "itemId", "ItemId"), cnt_keys=("rewardnum", "costnum", "num", "count")) -> Optional[List[Dict[str, int]]]:
    pairs = parse_reward_pairs(raw, id_keys=id_keys, cnt_keys=cnt_keys)
    if not pairs:
        return None
    return [{"ItemID": p["ItemID"], "RewardNum": p["Count"]} for p in pairs]


def parse_cost_pairs(raw: Any, id_keys=("itemid", "itemId", "ItemId"), cnt_keys=("costnum", "rewardnum", "num", "count")) -> List[Dict[str, int]]:
    pairs = parse_reward_pairs(raw, id_keys=id_keys, cnt_keys=cnt_keys)
    if not pairs:
        return []
    return [{"itemID": p["ItemID"], "costNum": p["Count"]} for p in pairs]


# ---------------------------------------------------------------------------
# Source loader: APK (+ optional hotfix dir, + optional lua-dir)
# ---------------------------------------------------------------------------

class LuaTableStore:
    def __init__(self) -> None:
        self.raw_texts: Dict[str, str] = {}
        self.parsed_cache: Dict[str, Dict[str, Any]] = {}

    def ingest_bytes(self, raw_bytes: bytes, source_label: str) -> Optional[str]:
        if not raw_bytes:
            return None
        # Check whether file is already plaintext Lua or XOR-encrypted
        head = raw_bytes[:300]
        if b"_Xls" in head and b".xls=" in head:
            dec = raw_bytes
        else:
            dec = xor_lua_bytes(raw_bytes)
            head = dec[:300]
            if b"_Xls" not in head:
                return None
        try:
            head_str = head.decode("utf-8", errors="ignore")
        except Exception:
            return None
        m = XLS_HEADER_RE.search(head_str)
        if not m:
            return None
        name = m.group(1)
        self.raw_texts[name] = dec.decode("utf-8", errors="replace")
        self.parsed_cache.pop(name, None)
        return name

    def load_from_apk(self, apk_path: Path) -> int:
        count = 0
        with zipfile.ZipFile(apk_path, "r") as zf:
            for info in zf.infolist():
                if not info.filename.startswith("assets/Data/") or info.is_dir():
                    continue
                data = zf.read(info.filename)
                if self.ingest_bytes(data, info.filename):
                    count += 1
        return count

    def load_from_hotfix_dir(self, hotfix_dir: Path) -> int:
        data_dir = hotfix_dir / "Data"
        if not data_dir.is_dir():
            data_dir = hotfix_dir
        count = 0
        for p in sorted(data_dir.iterdir()):
            if not p.is_file():
                continue
            if self.ingest_bytes(p.read_bytes(), str(p)):
                count += 1
        return count

    def load_from_plain_lua_dir(self, lua_dir: Path) -> int:
        count = 0
        for p in sorted(lua_dir.glob("*_Xls*.lua")):
            if not p.is_file():
                continue
            name = p.stem
            self.raw_texts[name] = p.read_text(encoding="utf-8", errors="replace")
            self.parsed_cache.pop(name, None)
            count += 1
        return count

    def get(self, name: str) -> Dict[str, Any]:
        if name in self.parsed_cache:
            return self.parsed_cache[name]
        txt = self.raw_texts.get(name)
        if txt is None:
            return {}
        parsed = parse_lua_xls_text(txt)
        self.parsed_cache[name] = parsed
        return parsed

    def get_merged(self, *names: str) -> Dict[str, Any]:
        merged: Dict[str, Any] = {}
        for n in names:
            merged.update(self.get(n))
        return merged


# ---------------------------------------------------------------------------
# Generators for all 10 external derived tables (<configDir>/generated/*.json.gz)
# ---------------------------------------------------------------------------

def build_activity_full_tables(store: LuaTableStore) -> Dict[str, Any]:
    event_metas = []
    for rid, r in sorted_rows(store.get("TimeeventData_Xls")):
        event_metas.append({
            "ID": rid,
            "Name": as_str(r.get("name")),
            "Type": as_int(r.get("type")),
            "IsResident": as_int(r.get("isResident")),
            "EventNumber": as_int(r.get("eventNumber")),
            "EventShowTime": as_int(r.get("eventShowTime")),
            "OpenTime": as_int(r.get("openTime")),
            "StartTime": as_int(r.get("startTime")),
            "EndTime": as_int(r.get("endTime")),
            "TaskGroup": as_int(r.get("taskGroup")),
            "CoinID": as_int(r.get("coinId")),
            "PointID": as_int(r.get("pointId")),
            "StoreID": as_int(r.get("storeId")),
            "PointRank": as_int_list(r.get("pointRank")),
            "RandomGroup": as_int_list(r.get("randomGroup")),
        })

    jigsaw_puzzles = [
        {
            "ID": rid,
            "Pieces": as_int_list(r.get("pieces")),
            "DropPreview": as_int_list(r.get("dropPreview")),
            "DropID": as_int(r.get("dropId")),
        }
        for rid, r in sorted_rows(store.get("JigsawpuzzleData_Xls"))
    ]
    jigsaw_pieces = [
        {"ID": rid, "UnlockPt": as_int(r.get("unlockPt", r.get("unlockPoint")))}
        for rid, r in sorted_rows(store.get("JigsawpuzzlepieceData_Xls"))
    ]
    level_games = [
        {
            "ID": rid,
            "TimeEventID": as_int(r.get("timeEventId")),
            "Levels": as_int_list(r.get("levels")),
        }
        for rid, r in sorted_rows(store.get("LevelgameData_Xls"))
    ]
    level_game_sections = [
        {
            "ID": rid,
            "Documents": as_int_list(r.get("documents")),
            "Type": as_int(r.get("type")),
            "WinScore": as_int(r.get("WinScore", r.get("winScore"))),
        }
        for rid, r in sorted_rows(store.get("LevelgamesectionData_Xls"))
    ]
    reasoning_groups = [
        {
            "ID": rid,
            "EventID": as_int(r.get("eventId")),
            "BaseIDs": as_int_list(r.get("baseId")),
            "ReasoningResult": as_int_list(r.get("reasoningResult")),
            "ClueIDs": as_int_list(r.get("clueId", r.get("clueIds"))),
            "DefaultEnding": as_int(r.get("defaultEnding")),
        }
        for rid, r in sorted_rows(store.get("ReasoningsandboxgroupData_Xls"))
    ]
    reasoning_bases = [
        {
            "ID": rid,
            "OpenType": as_int(r.get("openType")),
            "AreaClue": as_int_list(r.get("areaClue")),
        }
        for rid, r in sorted_rows(store.get("ReasoningsandboxbaseData_Xls"))
    ]
    reasoning_results = [
        {
            "ID": rid,
            "SandboxID": as_int(r.get("sandboxId")),
            "ClueList": as_int_list(r.get("clueList")),
            "UnlockSection": as_int(r.get("unlockSection")),
            "CorrectReasoning": as_int(r.get("correctReasoning")),
        }
        for rid, r in sorted_rows(store.get("ReasoningdataData_Xls"))
    ]
    reasoning_clues = [
        {
            "ID": rid,
            "EventID": as_int(r.get("eventId")),
            "OpenType": as_int(r.get("openType")),
        }
        for rid, r in sorted_rows(store.get("ReasoningcluedataData_Xls"))
    ]
    event_point_ranks = [
        {
            "id": rid,
            "pointNum": as_int(r.get("pointNum")),
            "rewardGroup": as_int(r.get("rewardGroup")),
            "belongGroup": as_int(r.get("belongGroup")),
        }
        for rid, r in sorted_rows(store.get("TimeeventpointrankData_Xls"))
    ]
    event_point_rank_groups = [
        {"id": rid, "mainIcon": as_str(r.get("mainIcon"))}
        for rid, r in sorted_rows(store.get("TimeeventpointrankgroupData_Xls"))
    ]
    return_events = [
        {
            "ID": rid,
            "UIType": as_int(r.get("uiType")),
            "EventDuration": as_int(r.get("eventDuration")),
            "PlotMainID": as_int(r.get("plotMainId")),
        }
        for rid, r in sorted_rows(store.get("ReturneventData_Xls"))
    ]
    return_reward_displays = [
        {
            "ID": rid,
            "UIType": as_int(r.get("uiType")),
            "CharacterID": as_int(r.get("characterId")),
        }
        for rid, r in sorted_rows(store.get("ReturneventreturnrewardData_Xls"))
    ]
    return_signins = [
        {
            "ID": rid,
            "GroupID": as_int(r.get("groupId")),
            "Rewards": as_int_list(r.get("rewards")),
            "RewardsNum": as_int_list(r.get("rewardsNum")),
        }
        for rid, r in sorted_rows(store.get("ReturneventsigninData_Xls"))
    ]
    return_task_groups = [
        {
            "ID": rid,
            "Tasks": as_int_list(r.get("tasks")),
            "CurrencyID": as_int(r.get("currencyId")),
        }
        for rid, r in sorted_rows(store.get("ReturneventtaskgroupData_Xls"))
    ]
    server_boss_groups = [
        {
            "ID": rid,
            "CurrencyID": as_int(r.get("currencyId")),
            "MaxChallengeNum": as_int(r.get("maxChallengeNum")),
            "DefaultChallengeNum": as_int(r.get("defaultChallengeNum")),
            "ChallengeRecharge": as_int(r.get("challengeNumRecharge")),
            "RechargeCoolDown": as_int(r.get("rechargeCoolDown")),
            "RankingGroup": as_int(r.get("rankingGroup")),
        }
        for rid, r in sorted_rows(store.get("TimeeventserverbossgroupData_Xls"))
    ]
    server_boss_battles = [
        {"ID": rid, "IsSpecialCost": as_int(r.get("isSpecialCost"))}
        for rid, r in sorted_rows(store.get("TimeeventserverbossbattleData_Xls"))
    ]
    server_boss_battle_rewards = [
        {
            "ID": rid,
            "RewardGroupID": as_int(r.get("rewardGroupId")),
            "DamageRequired": as_int(r.get("damageRequired")),
            "BattleReward": as_int(r.get("battleReward")),
        }
        for rid, r in sorted_rows(store.get("TimeeventserverbossbattlerewardData_Xls"))
    ]
    server_boss_modes = [
        {
            "ID": rid,
            "ModeBattle": as_int(r.get("modeBattle")),
            "ServerBossPhases": as_int_list(r.get("serverBossPhases")),
            "BattleRewardGroup": as_int(r.get("battleRewardGroup")),
        }
        for rid, r in sorted_rows(store.get("TimeeventserverbossmodesData_Xls"))
    ]
    server_boss_step_events = [
        {
            "ID": rid,
            "TriggerType": as_int(r.get("triggerType")),
            "TriggerParam": as_int_list(r.get("triggerParam")),
            "TriggeredPlot": as_int(r.get("triggeredPlot")),
        }
        for rid, r in sorted_rows(store.get("TimeeventserverbossstepeventsData_Xls"))
    ]

    promo_cum_gears = []
    for rid, r in sorted_rows(store.get("PromotionconfigData_Xls")):
        params = r.get("params")
        if not isinstance(params, dict):
            continue
        gears = params.get("gears")
        if not isinstance(gears, list) or not gears:
            continue
        tpl = as_int(r.get("template"))
        cost_ids = as_int_list(params.get("costIds"))
        cost_times = as_int_list(params.get("costTimes"))
        for idx, g in enumerate(gears, 1):
            if not isinstance(g, dict):
                continue
            promo_cum_gears.append({
                "PromotionID": rid,
                "Template": tpl,
                "GearID": as_int(g.get("id", idx)),
                "Cost": as_int(g.get("cost", g.get("need", g.get("count")))),
                "CostIDs": cost_ids,
                "CostTimes": cost_times,
                "Rewards": parse_reward_pairs(g.get("rewards")),
            })

    month_cards = [
        {
            "ID": rid,
            "Type": as_int(r.get("type")),
            "MaxNum": as_int(r.get("maxNum")),
            "Duration": as_int(r.get("time")),
            "PaymentID": as_int(r.get("paymentId")),
            "StoreID": as_int(r.get("storeId")),
            "GoodsID": as_int(r.get("goodsId")),
            "BuyRewards": parse_reward_pairs(r.get("buyReward")),
            "DailyReward": parse_reward_pairs(r.get("dailyReward")),
        }
        for rid, r in sorted_rows(store.get("MonthcardData_Xls"))
    ]
    event_pass_tasks = [
        {
            "ID": rid,
            "WhichGroup": as_int(r.get("whichGroup")),
            "WhichWeek": as_int(r.get("whichWeek")),
            "FunType": as_int(r.get("funType")),
            "Parameter": as_int_list(r.get("parameter")),
            "NextTask": as_int(r.get("nextTask")),
            "Rewards": parse_reward_pairs(r.get("rewards")),
        }
        for rid, r in sorted_rows(store.get("EventpasstaskData_Xls"))
    ]
    event_sections = [
        {
            "ID": rid,
            "Chapter": as_int(r.get("chapter")),
            "SectionType": as_int(r.get("sectionType")),
            "MapCost": as_int(r.get("mapCost")),
        }
        for rid, r in sorted_rows(store.get("TimeeventsectionData_Xls"))
    ]
    event_unchained_sections = [
        {
            "ID": rid,
            "BelongChapter": as_int(r.get("belongChapter")),
            "SectionCost": as_int(r.get("sectionCost")),
            "RewardIDs": as_int_list(r.get("rewardId")),
            "FirstRewards": as_int_list(r.get("firstRewardId", r.get("firstReward"))),
            "BattleID": as_int(r.get("battleId")),
        }
        for rid, r in sorted_rows(store.get("TimeeventunchainedsectionData_Xls"))
    ]
    event_spires = [
        {
            "ID": rid,
            "Group": as_int(r.get("group")),
            "EnterCost": as_int(r.get("enterCost")),
        }
        for rid, r in sorted_rows(store.get("TimeeventspireData_Xls"))
    ]
    event_fashion_chapters = [
        {
            "ID": rid,
            "EventID": as_int(r.get("eventId")),
            "Sections": as_int_list(r.get("sections")),
        }
        for rid, r in sorted_rows(store.get("TimeeventfashionchapterData_Xls"))
    ]
    event_goods_ids = [rid for rid, _ in sorted_rows(store.get("EventgoodsData_Xls"))]

    return {
        "eventMetas": event_metas,
        "jigsawPuzzles": jigsaw_puzzles,
        "jigsawPieces": jigsaw_pieces,
        "levelGames": level_games,
        "levelGameSections": level_game_sections,
        "reasoningGroups": reasoning_groups,
        "reasoningBases": reasoning_bases,
        "reasoningResults": reasoning_results,
        "reasoningClues": reasoning_clues,
        "eventPointRanks": event_point_ranks,
        "eventPointRankGroups": event_point_rank_groups,
        "returnEvents": return_events,
        "returnRewardDisplays": return_reward_displays,
        "returnSignIns": return_signins,
        "returnTaskGroups": return_task_groups,
        "serverBossGroups": server_boss_groups,
        "serverBossBattles": server_boss_battles,
        "serverBossBattleRewards": server_boss_battle_rewards,
        "serverBossModes": server_boss_modes,
        "serverBossStepEvents": server_boss_step_events,
        "promotionCumGears": promo_cum_gears,
        "monthCards": month_cards,
        "eventPassTasks": event_pass_tasks,
        "eventSections": event_sections,
        "eventUnchainedSections": event_unchained_sections,
        "eventSpires": event_spires,
        "eventFashionChapters": event_fashion_chapters,
        "eventGoodsIDs": event_goods_ids,
    }


def build_handbook_favor_voice(store: LuaTableStore) -> Dict[str, Any]:
    unlocks = store.get("UnlockData_Xls")
    unlock_ids = {as_int(r.get("id", k)) for k, r in unlocks.items() if isinstance(r, dict)}
    by_entity: Dict[str, Dict[str, int]] = {}
    group_ids: List[int] = []

    ag_all = store.get_merged("ArmorgirlData_Xls", "ArmorgirlData_Xls_1")
    for ag_id, _ in sorted_rows(ag_all):
        if ag_id < 10000000 or ag_id >= 20000000:
            continue
        series = (ag_id // 10000) % 10
        seq = ag_id % 10000
        base = 1000000 + series * 100000 + seq * 100
        lv6 = base + 6
        lv8 = base + 8
        lv10 = base + 10
        entry = {}
        if lv6 in unlock_ids:
            entry["Lv6"] = lv6
            group_ids.append(lv6)
        if lv8 in unlock_ids:
            entry["Lv8"] = lv8
            group_ids.append(lv8)
        if lv10 in unlock_ids:
            entry["Lv10"] = lv10
            group_ids.append(lv10)
        if entry:
            by_entity[str(ag_id)] = {
                "Lv6": entry.get("Lv6", 0),
                "Lv8": entry.get("Lv8", 0),
                "Lv10": entry.get("Lv10", 0),
            }

    for sup_id, _ in sorted_rows(store.get("SupportagData_Xls")):
        if sup_id < 20000000:
            continue
        prefix = (sup_id // 1000000) * 100000
        seq = sup_id % 10000
        lv6 = prefix + seq * 100 + 6
        lv8 = prefix + seq * 100 + 8
        lv10 = prefix + seq * 100 + 10
        if any(x in unlock_ids for x in (lv6, lv8, lv10)):
            by_entity[str(sup_id)] = {
                "Lv6": lv6 if lv6 in unlock_ids else 0,
                "Lv8": lv8 if lv8 in unlock_ids else 0,
                "Lv10": lv10 if lv10 in unlock_ids else 0,
            }
            for x in (lv6, lv8, lv10):
                if x in unlock_ids:
                    group_ids.append(x)

    group_ids = sorted(set(group_ids))
    return {"byEntityID": by_entity, "groupIDs": group_ids}


def build_mothership_support_tables(store: LuaTableStore) -> Dict[str, Any]:
    conds = [
        {
            "ID": rid,
            "Condition": as_str(r.get("condition")),
            "Params": as_int_list(r.get("params")),
            "Description": as_str(r.get("description")),
        }
        for rid, r in sorted_rows(store.get("ConditionData_Xls"))
    ]
    exp_skills = [
        {"ID": rid, "Name": as_str(r.get("name"))}
        for rid, r in sorted_rows(store.get("ExpeditionskillData_Xls"))
    ]
    furnishings = [
        {
            "ID": rid,
            "Note": as_str(r.get("note")),
            "Home": as_str(r.get("home")),
            "Level": as_int(r.get("level")),
            "Position": as_int(r.get("position")),
            "ClassType": as_int(r.get("classtype", r.get("classType"))),
            "Icon": as_str(r.get("icon")),
            "Shape": as_str(r.get("shape")),
            "Comfort": as_int(r.get("comfort")),
            "BuffID": as_int(r.get("buffId")),
            "GoodsID": as_int(r.get("goodsId")),
            "AgID": as_int(r.get("agId")),
            "NextID": as_int(r.get("nextId")),
            "CurrencyType": as_int(r.get("currencyType")),
            "CurrencyNum": as_int(r.get("currencyNum")),
            "FunctionType": as_int_list(r.get("functionType")),
            "FunctionOpen": as_int_list(r.get("functionOpen")),
        }
        for rid, r in sorted_rows(store.get("FurnishingData_Xls"))
    ]
    home_bubbles = [
        {"ID": rid, "FormExpression": as_str(r.get("formExpression"))}
        for rid, r in sorted_rows(store.get("HomebubbleData_Xls"))
    ]
    home_doors = [
        {
            "ID": rid,
            "Note": as_str(r.get("note")),
            "AnimatorObj": as_str(r.get("AnimatorObjName", r.get("animatorObj"))),
            "AnimTime": as_float(r.get("AnimTime", r.get("animTime"))),
            "AnimatorParam": as_str(r.get("AnimatorParam", r.get("animatorParam"))),
            "InRoom": as_int(r.get("InRoom", r.get("inRoom"))),
            "ConnectionRoom": as_int_list(r.get("connectionRoom")),
        }
        for rid, r in sorted_rows(store.get("HomedoorData_Xls"))
    ]
    home_role_ani = []
    home_role_show_map: Dict[str, int] = {}
    for rid, r in sorted_rows(store.get("HomeroleaniData_Xls")):
        sid = as_int(r.get("showid", r.get("showId")))
        home_role_ani.append({
            "ID": rid,
            "ShowID": sid,
            "Name": as_str(r.get("name")),
            "MoveSpeed": as_float(r.get("movespeed", r.get("moveSpeed"))),
            "MoveRoomCD": as_int(r.get("moveroomcd", r.get("moveRoomCD"))),
            "IdleAni": as_str(r.get("idleani", r.get("idleAni"))),
            "MoveAni": as_str(r.get("moveani", r.get("moveAni"))),
            "TouchAni": as_str(r.get("touchani", r.get("touchAni"))),
            "SitAni": as_str(r.get("sitani", r.get("sitAni"))),
            "EatAni": as_str(r.get("eatani", r.get("eatAni"))),
            "DrinkAni": as_str(r.get("drinkani", r.get("drinkAni"))),
            "ShowerInAni": as_str(r.get("showerinani", r.get("showerInAni"))),
        })
        if sid > 0:
            home_role_show_map[str(sid)] = rid

    rogue_sup = []
    rogue_sup_map: Dict[str, int] = {}
    for rid, r in sorted_rows(store.get("RoguesupportagData_Xls")):
        sag = as_int(r.get("supportAgId"))
        rogue_sup.append({
            "ID": rid,
            "Group": as_int(r.get("group")),
            "BaseAg": as_int(r.get("baseAg")),
            "SupportAgID": sag,
            "SkillGroup": as_int(r.get("skillGroup")),
            "UpgradeCondition": as_int(r.get("upgradeCondition")),
            "SkillInfo": as_str(r.get("skillInfo")),
            "LevelupInfo": as_str(r.get("levelupInfo")),
            "UpgradeID": as_int_list(r.get("upgradeId")),
            "UpgradeSkill": as_int_list(r.get("upgradeSkill")),
            "Unlock": as_int(r.get("unlock")),
            "UnlockChapter": as_int(r.get("unlockChapter")),
            "UnlockClearTimes": as_int(r.get("unlockClearTimes")),
            "UnlockSupportNum": as_int(r.get("unlockSupportNum")),
            "CodexShow": as_int(r.get("codexShow")),
        })
        if sag > 0:
            rogue_sup_map[str(sag)] = rid

    rogue_sg = [
        {
            "ID": rid,
            "Group": as_int(r.get("group")),
            "Icon": as_str(r.get("icon")),
            "ChangeAvailable": as_int(r.get("changeAvailable")),
            "Star": as_int(r.get("star")),
            "EventLink": as_int(r.get("eventLink")),
            "GetCost": as_int(r.get("getCost")),
            "UpdateCost": as_int(r.get("updateCost")),
            "ChangeCost": as_int(r.get("changeCost")),
            "CodexShow": as_int(r.get("codexShow")),
        }
        for rid, r in sorted_rows(store.get("RogueskillgroupData_Xls"))
    ]

    ag_meta = [
        {
            "ID": rid,
            "Element": as_int(r.get("element")),
            "Career": as_int(r.get("career")),
            "AgForce": as_int(r.get("agForce")),
            "AgTeam": as_int(r.get("agTeam")),
            "Rare": as_int(r.get("rare")),
            "ShowAG": as_int(r.get("showAG")),
            "ExSkill": as_int_list(r.get("exSkill")),
        }
        for rid, r in sorted_rows(store.get_merged("ArmorgirlData_Xls", "ArmorgirlData_Xls_1"))
    ]

    return {
        "conditionData": conds,
        "expeditionSkill": exp_skills,
        "furnishingData": furnishings,
        "homeBubbleData": home_bubbles,
        "homeDoorData": home_doors,
        "homeRoleAniData": home_role_ani,
        "homeRoleAniShowIDToID": home_role_show_map,
        "rogueSupportAGData": rogue_sup,
        "rogueSupportBySupportToID": rogue_sup_map,
        "rogueSkillGroup": rogue_sg,
        "armorGirlMeta": ag_meta,
    }


def build_shop_fashion_tables(store: LuaTableStore) -> Dict[str, Any]:
    fashion_data = []
    fashion_connect_owner: Dict[str, int] = {}
    fashion_connect_canonical: Dict[str, int] = {}
    default_fashion_by_belong: Dict[str, int] = {}

    for rid, r in sorted_rows(store.get("FashionData_Xls")):
        belong = as_int(r.get("agBelonging"))
        connect = as_int_list(r.get("showAgConnect"))
        def_mark = as_int(r.get("defaultMark"))
        fashion_data.append({
            "ID": rid,
            "Name": as_str(r.get("name")),
            "AgBelonging": belong,
            "ShowAgID": as_int(r.get("showAgId")),
            "ShowAgConnect": connect,
            "DefaultMark": def_mark,
            "FashionType": as_int_list(r.get("fashionType")),
            "FashionUnlock": as_int(r.get("fashionUnlock")),
            "UnlockParam": as_int(r.get("unlockParam")),
            "ShowAvatar": as_int(r.get("showAvatar")),
            "FashionLive2D": as_int(r.get("fashionLive2D")),
            "HomePageType": as_int(r.get("homePageType")),
            "BGTypeIndex": as_int(r.get("bgTypeIndex")),
        })
        if belong > 0:
            fashion_connect_owner[str(rid)] = belong
            if def_mark == 1 and str(belong) not in default_fashion_by_belong:
                default_fashion_by_belong[str(belong)] = rid
        if connect:
            for cid in connect:
                if cid > 0 and cid != rid:
                    fashion_connect_canonical[str(cid)] = rid
                    if belong > 0:
                        fashion_connect_owner[str(cid)] = belong

    show_ag_max = [
        {
            "ID": rid,
            "ResUIMaxName": as_str(r.get("resUIMaxName")),
            "PositionX": as_float(r.get("positionX")),
            "PositionY": as_float(r.get("positionY")),
            "Zoom": as_float(r.get("zoom")),
        }
        for rid, r in sorted_rows(store.get("ShowagmaxData_Xls"))
    ]
    payments = [
        {
            "ID": rid,
            "GoodsID": as_str(r.get("goodsId")),
            "GoodsType": as_int(r.get("goodsType")),
            "FalseCost": as_int(r.get("falseCost")),
        }
        for rid, r in sorted_rows(store.get("PaymentData_Xls"))
    ]
    month_cards = [
        {
            "ID": rid,
            "Type": as_int(r.get("type")),
            "Same": as_int_list(r.get("same")),
            "MaxNum": as_int(r.get("maxNum")),
            "BuyReward": parse_reward_num_pairs(r.get("buyReward")),
            "DailyType": as_int(r.get("dailyType")),
            "DailyReward": parse_reward_num_pairs(r.get("dailyReward")),
            "ExtraNum": as_int_list(r.get("extraNum")),
            "Time": as_int(r.get("time")),
            "PaymentID": as_int(r.get("paymentId")),
            "StoreID": as_int(r.get("storeId")),
            "GoodsID": as_int(r.get("goodsId")),
        }
        for rid, r in sorted_rows(store.get("MonthcardData_Xls"))
    ]
    currency_ex = [
        {
            "ID": rid,
            "ExchangeType": as_int(r.get("exchangeType")),
            "CurrencyType": as_int(r.get("currencyType")),
            "ExchangeTime": as_int(r.get("exchangeTime")),
            "TargetCurrency": as_int(r.get("targetCurrency")),
            "ExchangeRate": as_int(r.get("exchangeRate")),
            "MailType": as_int(r.get("mailType")),
        }
        for rid, r in sorted_rows(store.get("CurrencyexchangeData_Xls"))
    ]
    item_ex = [
        {
            "ID": rid,
            "ItemID": as_int(r.get("itemId")),
            "TargetItemID": as_int(r.get("targetItemId")),
            "CostNum": as_int(r.get("costNum")),
            "ExchangeNum": as_int(r.get("exchangeNum")),
            "ExchangeStartTime": as_int(r.get("exchangeStartTime")),
            "MailType": as_int(r.get("mailType")),
        }
        for rid, r in sorted_rows(store.get("ItemexchangeData_Xls"))
    ]
    random_tips = [
        {
            "ID": rid,
            "GroupID": as_int(r.get("groupId")),
            "Star": as_int(r.get("star")),
            "Type": as_int_list(r.get("type")),
            "SectionID": as_int(r.get("sectionId")),
        }
        for rid, r in sorted_rows(store.get("RandomstoretipData_Xls"))
    ]
    return {
        "fashionData": fashion_data,
        "fashionConnectOwner": fashion_connect_owner,
        "fashionConnectCanonical": fashion_connect_canonical,
        "defaultFashionByBelong": default_fashion_by_belong,
        "showAgMax": show_ag_max,
        "paymentData": payments,
        "monthCardData": month_cards,
        "currencyExchange": currency_ex,
        "itemExchangeData": item_ex,
        "randomStoreTip": random_tips,
    }


def build_story_drop_tables(store: LuaTableStore) -> Dict[str, Any]:
    chapter_chests = [
        {
            "ID": rid,
            "StarCondition": as_int(r.get("starLevel")),
            "Rewards": parse_reward_num_pairs(r.get("boxReward")),
        }
        for rid, r in sorted_rows(store.get("ChapterchestData_Xls"))
    ]
    chapter_data = []
    section_to_chapter: Dict[str, int] = {}
    chapter_section_order: Dict[str, List[int]] = {}
    for rid, r in sorted_rows(store.get("ChapterData_Xls")):
        secs = as_int_list(r.get("sections")) or []
        chapter_data.append({
            "ID": rid,
            "Type": as_int(r.get("type")),
            "NormalID": as_int(r.get("normal")),
            "HardID": as_int(r.get("hard")),
            "Sections": secs if secs else None,
            "FinalSectionID": as_int(r.get("finalSectionId")),
            "FinalSectionOff": as_int(r.get("finalSectionOff")),
            "AllStar": as_int(r.get("allStar")),
            "ChapterChest": as_int_list(r.get("chapterChest")),
            "Display": as_int(r.get("display")),
            "DisplayTime": as_int(r.get("displaytime", r.get("displayTime"))),
        })
        if secs:
            chapter_section_order[str(rid)] = secs
            for sid in secs:
                section_to_chapter[str(sid)] = rid

    ag_story = [
        {
            "ID": rid,
            "Favorability": as_int(r.get("favorability")),
            "TaskID": as_int(r.get("taskId")),
        }
        for rid, r in sorted_rows(store.get("AgstoryData_Xls"))
    ]
    dark_area = [
        {
            "ID": rid,
            "Group": as_int(r.get("group")),
            "UnlockID": as_int(r.get("unlockId")),
            "BattleID": as_int(r.get("battleId")),
            "Rewards": parse_reward_num_pairs(r.get("rewardId", r.get("firstRewardDisplay"))),
            "ServerRewardID": as_int_list(r.get("serverRewardId")),
        }
        for rid, r in sorted_rows(store.get("DarkareaData_Xls"))
    ]
    spire = [
        {
            "ID": rid,
            "Group": as_int(r.get("group")),
            "UnlockID": as_int(r.get("unlockId")),
            "BattleID": as_int(r.get("battleId")),
            "RewardID": parse_reward_num_pairs(r.get("rewardId")),
            "FirstRewardDisplay": parse_reward_num_pairs(r.get("firstRewardDisplay")),
            "ServerRewardID": as_int_list(r.get("serverRewardId")),
        }
        for rid, r in sorted_rows(store.get("SpireData_Xls"))
    ]
    section_skip = []
    skip_cost_ids: set[int] = set()
    for rid, r in sorted_rows(store.get_merged("SectionData_Xls", "SectionData_Xls_1")):
        skip_battle = as_int(r.get("SkipBattle", r.get("skipBattle")))
        res_skip = as_int(r.get("residentSkip"))
        skip_consume = as_int_list(r.get("SkipConsume", r.get("skipConsume")))
        skip_reward = as_int_list(r.get("SkipRewardid", r.get("skipRewardId")))
        res_skip_reward = as_int_list(r.get("residentSkipReward"))
        res_reward = as_int_list(r.get("residentRewairdId", r.get("residentReward")))
        if skip_consume:
            skip_cost_ids.update(skip_consume)
        if skip_battle > 0 or res_skip > 0 or skip_consume or res_reward:
            section_skip.append({
                "ID": rid,
                "Chapter": as_int(r.get("chapter")),
                "SectionType": as_int(r.get("sectionType")),
                "Exp": as_int(r.get("exp")),
                "SkipBattle": skip_battle,
                "SkipConsume": skip_consume,
                "SkipRewardID": skip_reward,
                "ResidentSkip": res_skip,
                "ResidentSkipReward": res_skip_reward,
                "ResidentReward": res_reward,
                "SectionStar": as_int_list(r.get("sectionStar")),
            })
    item_costs_all = store.get_merged("ItemcostData_Xls", "ItemcostData_Xls_1", "ItemcostData_Xls_2")
    lua_item_cost = []
    for cid in sorted(skip_cost_ids):
        row = item_costs_all.get(str(cid))
        if isinstance(row, dict):
            lua_item_cost.append({
                "ID": cid,
                "ItemCost": parse_reward_num_pairs(row.get("itemCost"), cnt_keys=("costnum", "rewardnum", "num")),
                "MoneyCost": parse_reward_num_pairs(row.get("moneyCost"), cnt_keys=("costnum", "rewardnum", "num")),
            })
    cg_events = [
        {
            "ID": rid,
            "LockID": as_int(r.get("LockID", r.get("lockId"))),
            "IsFashion": as_int(r.get("IsFashion", r.get("isFashion"))),
            "LockFashionID": as_int(r.get("LockFashionID", r.get("lockFashionId"))),
            "BgTypeIndex": as_int(r.get("BgTypeIndex", r.get("bgTypeIndex"))),
        }
        for rid, r in sorted_rows(store.get("HandbookcgeventData_Xls"))
    ]
    return {
        "chapterChest": chapter_chests,
        "chapterData": chapter_data,
        "sectionToChapter": section_to_chapter,
        "chapterSectionOrder": chapter_section_order,
        "agStory": ag_story,
        "darkAreaLua": dark_area,
        "spireLua": spire,
        "sectionSkip": section_skip,
        "luaItemCost": lua_item_cost,
        "handbookCGEvent": cg_events,
    }


def build_systems_full_tables(store: LuaTableStore) -> Dict[str, Any]:
    func_open = [
        {
            "id": rid,
            "openTime": as_int(r.get("openTime")),
            "conditionType": as_int(r.get("conditionType")),
            "conditionParam": as_int(r.get("conditionParam")),
            "priority": as_int(r.get("priority")),
            "isShow": as_int(r.get("isShow")),
            "title": as_str(r.get("title")),
        }
        for rid, r in sorted_rows(store.get("FunctionopenData_Xls"))
    ]
    gvg_seasons = [
        {
            "ID": rid,
            "SeasonName": as_str(r.get("seasonName")),
            "SeasonStartTime": as_int(r.get("seasonStartTime")),
            "SeasonEndTime": as_int(r.get("seasonEndTime")),
            "PrepareStartTime": as_int(r.get("prepareStartTime")),
            "PrepareEndTime": as_int(r.get("prepareEndTime")),
            "RankRewardIsOpen": as_int(r.get("rankRewardIsOpen")),
            "LastSeasonID": as_int(r.get("lastSeasonId")),
            "NextSeasonID": as_int(r.get("nextSeasonId")),
            "SeasonReward": as_int(r.get("seasonReward")),
            "MapScene": as_int(r.get("mapScene")),
            "GvgSeasonBattle": as_int(r.get("gvgSeasonBattle")),
        }
        for rid, r in sorted_rows(store.get("GuildgvgseasonData_Xls"))
    ]
    gvg_rounds = [
        {
            "ID": rid,
            "SeasonID": as_int(r.get("seasonId")),
            "SeasonName": as_str(r.get("seasonName")),
            "StartTime": as_int(r.get("startTime")),
            "EndTime": as_int(r.get("endTime")),
            "LastRound": as_int(r.get("lastRound")),
            "NextRound": as_int(r.get("nextRound")),
        }
        for rid, r in sorted_rows(store.get("GuildgvgroundsData_Xls"))
    ]
    gvg_factions = [
        {"ID": rid, "Name": as_str(r.get("name"))}
        for rid, r in sorted_rows(store.get("GuildgvgfactionData_Xls"))
    ]
    gvg_grade_rewards = [
        {
            "ID": rid,
            "GradeNum": as_int(r.get("gradeNum")),
            "GradePoint": as_int(r.get("gradePoint")),
            "GradeRank": as_int(r.get("gradeRank")),
            "GvgWinReward": as_int(r.get("gvgWinReward")),
            "GvgWinNum": as_int(r.get("gvgWinRewardNum")),
            "GvgLoseReward": as_int(r.get("gvgLoseReward")),
            "GvgLoseNum": as_int(r.get("gvgLoseRewardNum")),
            "AtkWinReward": as_int(r.get("atkWinReward")),
            "AtkWinNum": as_int(r.get("atkWinRewardNum")),
            "AtkDrawReward": as_int(r.get("atkDrawReward")),
            "AtkDrawNum": as_int(r.get("atkDrawRewardNum")),
            "AtkNumReward1": as_int(r.get("atkNumReward1")),
            "AtkNumCount1": as_int(r.get("atkNumReward1Num")),
            "AtkNumReward2": as_int(r.get("atkNumReward2")),
            "AtkNumCount2": as_int(r.get("atkNumReward2Num")),
            "AtkNumReward3": as_int(r.get("atkNumReward3")),
            "AtkNumCount3": as_int(r.get("atkNumReward3Num")),
        }
        for rid, r in sorted_rows(store.get("GuildgvggraderewardData_Xls"))
    ]
    guild_tasks = [
        {
            "ID": rid,
            "FunType": as_int(r.get("funType")),
            "Parameter": as_int_list(r.get("parameter")),
            "Rewards": parse_reward_pairs(r.get("rewards")),
            "PlayerContribution": as_int(r.get("playerContribution")),
            "GuildContribution": as_int(r.get("guildContribution")),
            "GuildExp": as_int(r.get("guildExp")),
            "Fresh": as_int(r.get("fresh")),
        }
        for rid, r in sorted_rows(store.get("GuildtaskData_Xls"))
    ]
    guild_supports = [
        {
            "ID": rid,
            "Item": as_int(r.get("item")),
            "MaxNum": as_int(r.get("maxNum")),
            "SupNum": as_int(r.get("supNum")),
            "SupReward": parse_reward_pairs(r.get("supReward")),
            "PlayerContribution": as_int(r.get("playerContribution")),
            "GuildContribution": as_int(r.get("guildContribution")),
            "GuildExp": as_int(r.get("guildExp")),
        }
        for rid, r in sorted_rows(store.get("GuildsupportData_Xls"))
    ]
    guild_signins = [
        {
            "ID": rid,
            "SigninNum": as_int(r.get("signinNum")),
            "Rewards": parse_reward_pairs(r.get("reward")),
            "PlayerContribution": as_int(r.get("playerContribution")),
            "GuildContribution": as_int(r.get("guildContribution")),
            "GuildExp": as_int(r.get("guildExp")),
        }
        for rid, r in sorted_rows(store.get("GuildsigninData_Xls"))
    ]
    guild_icons = [rid for rid, _ in sorted_rows(store.get("GuildiconData_Xls"))]
    guild_frames = [rid for rid, _ in sorted_rows(store.get("GuildiconframeData_Xls"))]
    guild_buffs = [
        {
            "ID": rid,
            "Type": as_int(r.get("tpye", r.get("type"))),
            "Val": as_int(r.get("val")),
            "Time": as_int(r.get("time")),
            "Limit": as_int(r.get("limit")),
        }
        for rid, r in sorted_rows(store.get("GuildbuffData_Xls"))
    ]
    guild_boss_meta = [
        {
            "ID": rid,
            "Element": as_int(r.get("element")),
            "BossTime": as_int(r.get("bossTime")),
            "Rewards": parse_reward_pairs(r.get("rewardId")),
            "ServerRewards": as_int_list(r.get("serverRewardId")),
        }
        for rid, r in sorted_rows(store.get("GuildbossData_Xls"))
    ]
    guild_boss_rank = [
        {
            "ID": rid,
            "RankWord": as_str(r.get("rankWord")),
            "RankPoint": as_int(r.get("rankPoint")),
            "RankReward": as_int(r.get("rankReward")),
            "RankRewardNum": as_int(r.get("rankRewardnum", r.get("rankRewardNum"))),
        }
        for rid, r in sorted_rows(store.get("GuildbossrankData_Xls"))
    ]
    guild_boss_sec = [
        {
            "ID": rid,
            "ActivityID": as_int(r.get("activityId")),
            "Difficulty": as_int(r.get("difficulty")),
            "Power": as_int(r.get("power")),
            "RequiredGuildLevel": as_int(r.get("requiredGuildLevel")),
            "UnlockBossID": as_int(r.get("unlockBossId")),
            "BossGroupID": as_int(r.get("bossGroupId")),
            "FirstRewardID": as_int_list(r.get("firstRewardId")),
            "OrdinaryRewardID": as_int_list(r.get("ordinaryRewardId")),
        }
        for rid, r in sorted_rows(store.get("GuildbosssectionData_Xls"))
    ]
    guild_boss_tasks = [
        {
            "ID": rid,
            "ActivityID": as_int(r.get("activityId")),
            "FunType": as_int(r.get("funType")),
            "Parameter": as_int_list(r.get("parameter")),
            "Rewards": parse_reward_pairs(r.get("rewards")),
        }
        for rid, r in sorted_rows(store.get("GuildbosstaskData_Xls"))
    ]
    rogue_codex = [
        {
            "ID": rid,
            "CodexType": as_int(r.get("codexType")),
            "StarCnt": as_int(r.get("starCnt")),
            "RewardID": as_int(r.get("rewardId")),
        }
        for rid, r in sorted_rows(store.get("RoguecodexrewardData_Xls"))
    ]
    rogue_cfg: Dict[str, List[int]] = {}
    for _, r in sorted_rows(store.get("RogueconfigData_Xls")):
        name = as_str(r.get("settingName"))
        vals = as_int_list(r.get("value"))
        if name and vals is not None:
            rogue_cfg[name] = vals

    ag_resets = [
        {
            "ID": rid,
            "AgID": as_int(r.get("agId")),
            "StartTime": as_int(r.get("startTime")),
            "EndTime": as_int(r.get("endTime")),
            "Level": as_int(r.get("level")),
            "CatBall": as_int_list(r.get("catBall")),
            "CatBallExp": as_int_list(r.get("catBallExp")),
        }
        for rid, r in sorted_rows(store.get("AgresetData_Xls"))
    ]
    quick_equip = [
        {
            "ID": rid,
            "Note": as_str(r.get("note")),
            "SuitID": as_int_list(r.get("suitId")),
            "MainProp4": as_str_list(r.get("mainProp4")),
            "MainProp5": as_str_list(r.get("mainProp5")),
            "MainProp6": as_str_list(r.get("mainProp6")),
            "PropInclination": as_int(r.get("propInclination")),
        }
        for rid, r in sorted_rows(store.get("QuickequipmentpreinstallData_Xls"))
    ]
    step_gacha = []
    for rid, r in sorted_rows(store.get("StepgachacontentData_Xls")):
        cond = as_int_list(r.get("stepCondition")) or []
        rew = as_int_list(r.get("stepReward")) or []
        step_gacha.append({
            "ID": rid,
            "NextID": as_int(r.get("nextId")),
            "StepGroup": as_int(r.get("stepGroup")),
            "DrawCountNeeded": cond[1] if len(cond) >= 2 else (cond[0] if cond else 0),
            "StepBonusReward": as_int(r.get("stepBonusReward")),
            "RewardItemID": rew[0] if len(rew) >= 1 else 0,
            "RewardCount": rew[1] if len(rew) >= 2 else 0,
        })
    arena_rules = [
        {
            "ID": rid,
            "UpIntegral": as_int(r.get("upIntegral")),
            "AttWinScore": as_int(r.get("attWinScore")),
            "AttWinCoin": as_int(r.get("attWinCoin")),
            "AttLoseScore": as_int(r.get("attLoseScore")),
            "AttLoseCoin": as_int(r.get("attLoseCoin")),
        }
        for rid, r in sorted_rows(store.get("ArenaData_Xls"))
    ]
    arena_list = []
    for rid, r in sorted_rows(store.get("ArenalistData_Xls")):
        rk = as_int_list(r.get("listrewardkey")) or []
        arena_list.append({
            "ID": rid,
            "JJCList": as_int(r.get("jjclist")),
            "ListReward": as_int(r.get("listreward")),
            "KeyID": rk[0] if len(rk) >= 1 else 0,
            "KeyCount": rk[1] if len(rk) >= 2 else 0,
        })
    arena_season_pts = []
    for rid, r in sorted_rows(store.get("ArenaseasonpointData_Xls")):
        rc = as_int_list(r.get("rankCondition")) or []
        arena_season_pts.append({
            "ID": rid,
            "PointReward": as_int(r.get("pointReward")),
            "MinRank": rc[0] if len(rc) >= 1 else 0,
            "MaxRank": rc[1] if len(rc) >= 2 else (rc[0] if rc else 0),
        })
    arena_season_rew = [
        {
            "ID": rid,
            "SeasonRewardGroup": as_int(r.get("seasonRewardGroup")),
            "SeasonRank": as_int(r.get("seasonRank")),
            "SeasonReward": as_int(r.get("seasonReward")),
            "ShowRewards": parse_reward_pairs(r.get("seasonRewardShow")),
        }
        for rid, r in sorted_rows(store.get("ArenaseasonrewardData_Xls"))
    ]
    rta_grades = [
        {
            "ID": rid,
            "GradeName": as_str(r.get("gradeName")),
            "GradeUpPoint": as_int(r.get("gradeUpPoint")),
            "GradeUpRank": as_int(r.get("gradeUpRank")),
            "PointWin": as_int(r.get("pointWin")),
            "PointLose": as_int(r.get("pointLose")),
            "PointDraw": as_int(r.get("pointDraw")),
            "PointAutoLoseTime": as_int(r.get("pointAutoLoseTime")),
            "PointAutoLoseRate": as_int(r.get("pointAutoLoseRate")),
        }
        for rid, r in sorted_rows(store.get("RealtimearenaData_Xls"))
    ]
    rta_settings: Dict[str, Optional[List[int]]] = {}
    for _, r in sorted_rows(store.get("RealtimearenasettingData_Xls")):
        name = as_str(r.get("settingName"))
        vals = as_int_list(r.get("value"))
        if name:
            rta_settings[name] = vals

    return {
        "functionOpenRows": func_open,
        "guildGvgSeasonRows": gvg_seasons,
        "guildGvgRoundRows": gvg_rounds,
        "guildGvgFactionRows": gvg_factions,
        "guildGvgGradeRewardRows": gvg_grade_rewards,
        "guildTaskRows": guild_tasks,
        "guildSupportRows": guild_supports,
        "guildSigninMilestoneRows": guild_signins,
        "guildIconIDRows": guild_icons,
        "guildIconFrameIDRows": guild_frames,
        "guildBuffRows": guild_buffs,
        "guildBossMetaRows": guild_boss_meta,
        "guildBossRankRows": guild_boss_rank,
        "guildBossSectionRows": guild_boss_sec,
        "guildBossTaskRows": guild_boss_tasks,
        "rogueCodexRewardRows": rogue_codex,
        "rogueConfigValues": rogue_cfg,
        "agResetRows": ag_resets,
        "quickEquipPreinstallRows": quick_equip,
        "stepGachaContentRows": step_gacha,
        "arenaMatchRuleRows": arena_rules,
        "arenaListRewardRows": arena_list,
        "arenaSeasonPointRows": arena_season_pts,
        "arenaSeasonRewardRows": arena_season_rew,
        "realtimeArenaGradeRows": rta_grades,
        "realtimeArenaSettings": rta_settings,
    }


def build_item_domain_tables(store: LuaTableStore) -> Dict[str, Any]:
    opt_gift: Dict[str, Any] = {}
    for rid, r in sorted_rows(store.get("OptiongiftData_Xls")):
        br = as_int_list(r.get("buyReward")) or []
        opt_gift[str(rid)] = {
            "id": rid,
            "type": as_int(r.get("type")),
            "buyRewardID": br[0] if len(br) >= 1 else 0,
            "buyRewardCount": br[1] if len(br) >= 2 else 0,
            "optionReward": as_int_list(r.get("optionReward")) or [],
        }
    fashion_owner: Dict[str, int] = {}
    for rid, r in sorted_rows(store.get("FashionData_Xls")):
        belong = as_int(r.get("agBelonging"))
        if belong > 0:
            fashion_owner[str(rid)] = belong
            for cid in (as_int_list(r.get("showAgConnect")) or []):
                if cid > 0:
                    fashion_owner[str(cid)] = belong

    suit_pieces: Dict[str, List[int]] = {}
    for rid, r in sorted_rows(store.get("FurnituresuitsData_Xls")):
        raw_pd = r.get("pointdefaultId")
        pieces: List[int] = []
        if isinstance(raw_pd, dict):
            for v in raw_pd.values():
                if isinstance(v, list):
                    pieces.extend(as_int(x) for x in v if as_int(x) > 0)
                elif as_int(v) > 0:
                    pieces.append(as_int(v))
        elif isinstance(raw_pd, list):
            for v in raw_pd:
                if isinstance(v, list):
                    pieces.extend(as_int(x) for x in v if as_int(x) > 0)
                elif as_int(v) > 0:
                    pieces.append(as_int(v))
        if pieces:
            suit_pieces[str(rid)] = sorted(set(pieces))

    return {
        "optionGift": opt_gift,
        "fashionOwner": fashion_owner,
        "avatarIDs": [rid for rid, _ in sorted_rows(store.get("AvatarData_Xls"))],
        "avatarFrameIDs": [rid for rid, _ in sorted_rows(store.get("AvatarframeData_Xls"))],
        "namecardIDs": [rid for rid, _ in sorted_rows(store.get("NamecardData_Xls"))],
        "commanderBGIDs": [rid for rid, _ in sorted_rows(store.get("BgcaptainData_Xls"))],
        "furnishingIDs": [rid for rid, _ in sorted_rows(store.get("FurnishingData_Xls"))],
        "furnitureSuitPieces": suit_pieces,
    }


def build_profile_tables(store: LuaTableStore) -> Dict[str, Any]:
    phys: Dict[str, Any] = {}
    for rid, r in sorted_rows(store.get("PhysicalconversionData_Xls")):
        phys[str(rid)] = {
            "itemID": as_int(r.get("ItemId", r.get("itemId"))),
            "cost": as_int(r.get("Cost", r.get("cost"))),
            "specifi": as_int(r.get("Specifi", r.get("specifi"))),
            "exchangeLimit": as_int(r.get("exchangeLimit")),
        }
    item_ex: Dict[str, Any] = {}
    for rid, r in sorted_rows(store.get("ItemexchangeData_Xls")):
        item_ex[str(rid)] = {
            "itemID": as_int(r.get("itemId")),
            "targetItemID": as_int(r.get("targetItemId")),
            "costNum": as_int(r.get("costNum")),
            "exchangeNum": as_int(r.get("exchangeNum")),
        }
    item_comp: Dict[str, int] = {
        str(rid): as_int(r.get("cost"))
        for rid, r in sorted_rows(store.get("ItemcompositeData_Xls"))
    }
    item_cost: Dict[str, Any] = {}
    for rid, r in sorted_rows(store.get_merged("ItemcostData_Xls", "ItemcostData_Xls_1", "ItemcostData_Xls_2")):
        item_cost[str(rid)] = {
            "itemCost": parse_cost_pairs(r.get("itemCost"), cnt_keys=("costnum", "rewardnum", "num")),
            "moneyCost": parse_cost_pairs(r.get("moneyCost"), cnt_keys=("costnum", "rewardnum", "num")),
        }
    exp_tasks: Dict[str, Any] = {
        str(rid): parse_cost_pairs(r.get("rewards"), cnt_keys=("rewardnum", "costnum", "num"))
        for rid, r in sorted_rows(store.get("ExperiencetaskData_Xls"))
    }
    exp_tbl: Dict[str, Any] = {
        str(rid): {
            "parameter": as_int_list(r.get("parameter", r.get("unlock"))) or [],
            "rewards": parse_cost_pairs(r.get("reward"), cnt_keys=("rewardnum", "costnum", "num")),
        }
        for rid, r in sorted_rows(store.get("ExperienceData_Xls"))
    }
    return {
        "physicalConversion": phys,
        "itemExchange": item_ex,
        "itemComposite": item_comp,
        "itemCost": item_cost,
        "experienceTaskRewards": exp_tasks,
        "experienceTable": exp_tbl,
    }


def build_currency_catalog(store: LuaTableStore) -> Dict[str, Any]:
    all_ids = [rid for rid, _ in sorted_rows(store.get("CurrencyData_Xls"))]
    extra_ids = [cid for cid in all_ids if cid not in NAMED_CURRENCY_IDS]
    return {
        "allCurrencyIDs": all_ids,
        "extraCurrencyIDs": extra_ids,
    }


def build_gm_catalog_translations(store: LuaTableStore) -> Dict[str, str]:
    prefixes = (
        "Avatar_", "AvatarFrame_", "Avatarframe_", "Namecard_", "BgCaptain_", "Bgcaptain_",
        "Fashion_", "Itemshow_", "Furnishing_", "Furnituresuits_", "Showag_", "Equipsuit_",
        "Supercatball", "Supportag_", "Exclusiveweapon_",
    )
    out: Dict[str, str] = {}
    for shard in ("I18nData_Xls", "I18nData_Xls_1", "I18nData_Xls_2", "I18nData_Xls_3", "I18nData_Xls_4"):
        for k, row in store.get(shard).items():
            if not isinstance(row, dict):
                continue
            key = as_str(row.get("id", k))
            val = as_str(row.get("value"))
            if key and val and key.startswith(prefixes):
                out[key] = val
    return out


# ---------------------------------------------------------------------------
# Derived helper JSONs in data/config/
# ---------------------------------------------------------------------------

def build_chapter_chest_index(store: LuaTableStore) -> Dict[str, List[int]]:
    out: Dict[str, List[int]] = {}
    for rid, r in sorted_rows(store.get("ChapterData_Xls")):
        chests = as_int_list(r.get("chapterChest")) or []
        out[str(rid)] = chests
    return out


def build_handbook_unlock_groups(store: LuaTableStore) -> Tuple[Dict[str, Any], Dict[str, Any]]:
    hb_groups: Dict[str, Any] = {}
    sup_groups: Dict[str, Any] = {}
    for rid, r in sorted_rows(store.get("UnlockData_Xls")):
        ev_ids = as_int_list(r.get("unlockContentType11")) or []
        cg_ids = as_int_list(r.get("unlockContentType12")) or []
        en_ids = as_int_list(r.get("unlockContentType14")) or []
        ct = as_int_list(r.get("contentType")) or []
        if ev_ids or cg_ids or en_ids:
            hb_groups[str(rid)] = {
                "id": rid,
                "contentType": ct,
                "eventIds": ev_ids,
                "cgIds": cg_ids,
                "entryIds": en_ids,
            }
        sup_ids = as_int_list(r.get("unlockContentType5")) or []
        if sup_ids:
            sup_groups[str(rid)] = {
                "id": rid,
                "supportIds": sup_ids,
                "contentType": ct,
            }
    return hb_groups, sup_groups


# ---------------------------------------------------------------------------
# Write helpers & minimal CDN bootstrap
# ---------------------------------------------------------------------------

def write_json(path: Path, data: Any) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as fh:
        json.dump(data, fh, ensure_ascii=False, separators=(",", ":"))


def write_json_gz(path: Path, data: Any) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    raw = json.dumps(data, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    with gzip.open(path, "wb", compresslevel=6) as fh:
        fh.write(raw)


def ensure_minimal_cdn(out_root: Path, hotfix_dir: Optional[Path]) -> None:
    cdn_ag = out_root / "cdn" / "go.OtakuGames.ArteryGear.bilibili" / "files" / "ag_game"
    ver_file = cdn_ag / "version"
    files_manifest = cdn_ag / "files"
    if hotfix_dir is not None and (hotfix_dir / "version").is_file():
        print(f"[CDN] Hotfix directory provided ({hotfix_dir}); point AGF_CDN_DIR to its parent or copy files/ag_game into {cdn_ag}")
        return
    if ver_file.exists():
        print(f"[CDN] Existing version file kept untouched: {ver_file}")
        return
    cdn_ag.mkdir(parents=True, exist_ok=True)
    # Version "0" tells the patched client no extra hotfix download is needed.
    ver_file.write_text("0\n", encoding="utf-8")
    if not files_manifest.exists():
        files_manifest.write_text("", encoding="utf-8")
    print(f"[CDN] Created minimal base-APK hotfix stub (version=0): {cdn_ag}")


def extract_gm_icons_from_apk(apk_path: Path, hotfix_dir: Optional[Path], out_zip: Path) -> None:
    try:
        import UnityPy  # type: ignore
        from PIL import Image  # type: ignore
    except ImportError:
        print("[ICONS] Skipping GM icon extraction (install `pip install UnityPy Pillow` to enable --extract-icons).")
        return

    print("[ICONS] Scanning Unity UI atlases for GM console icons...")
    sprites: Dict[str, bytes] = {}
    import io

    def ingest_bundle_bytes(raw: bytes, label: str) -> None:
        try:
            env = UnityPy.load(raw)
        except Exception:
            return
        for obj in env.objects:
            if obj.type.name != "Sprite":
                continue
            try:
                name = obj.peek_name()
                if not name or name in sprites:
                    continue
                if not any(name.startswith(p) for p in ("spr_", "icon_", "equip_", "store_", "pic_")):
                    continue
                img = obj.read().image
                if img is None:
                    continue
                buf = io.BytesIO()
                img.convert("RGBA").save(buf, format="WEBP", quality=82, method=4)
                sprites[name] = buf.getvalue()
            except Exception:
                continue

    if hotfix_dir is not None:
        res_dir = hotfix_dir / "Resources"
        if res_dir.is_dir():
            for p in sorted(res_dir.glob("uiatlas_*")):
                if p.is_file():
                    ingest_bundle_bytes(p.read_bytes(), p.name)

    with zipfile.ZipFile(apk_path, "r") as zf:
        for info in zf.infolist():
            bn = os.path.basename(info.filename)
            if info.filename.startswith("assets/Resources/") and (bn.startswith("uiatlas_") or bn == "init_icon.data"):
                ingest_bundle_bytes(zf.read(info.filename), bn)

    if not sprites:
        print("[ICONS] No sprites extracted.")
        return

    out_zip.parent.mkdir(parents=True, exist_ok=True)
    index_map: Dict[str, str] = {}
    with zipfile.ZipFile(out_zip, "w", compression=zipfile.ZIP_STORED) as zout:
        for name, webp in sorted(sprites.items()):
            stem = re.sub(r"[^a-z0-9_-]+", "_", name.lower()).strip("_") or "icon"
            fname = f"{stem}.webp"
            index_map[name] = fname
            zout.writestr(fname, webp)
        zout.writestr("manifest.json", json.dumps({"sprites": index_map}, ensure_ascii=False))
    print(f"[ICONS] Wrote {len(sprites)} icons -> {out_zip}")


# ---------------------------------------------------------------------------
# Main CLI
# ---------------------------------------------------------------------------

def main() -> int:
    ap = argparse.ArgumentParser(
        description="Extract AGFNEW server configs & derived tables from your original game APK."
    )
    ap.add_argument("--apk", required=True, help="Path to the original Artery Gear: Fusion APK (e.g. jdzjjb.apk)")
    ap.add_argument(
        "--hotfix-dir",
        default="",
        help="Path to client hotfix data pack directory (files/ag_game). Auto-detected under <out>/cdn/... if present",
    )
    ap.add_argument(
        "--lua-dir",
        default="",
        help="Optional directory of already-decrypted *_Xls.lua tables (advanced / testing)",
    )
    ap.add_argument("--out", default=".", help="Target server root directory (default: current directory)")
    ap.add_argument(
        "--generated-only",
        action="store_true",
        help="Only generate the 10 external derived tables under data/config/generated/ (preserve existing data/config/*.json)",
    )
    ap.add_argument("--extract-icons", action="store_true", help="Also extract GM web console icons (requires UnityPy + Pillow)")
    args = ap.parse_args()

    t0 = time.time()
    apk_path = Path(args.apk).resolve()
    if not apk_path.is_file():
        print(f"ERROR: APK not found: {apk_path}", file=sys.stderr)
        return 1

    out_root = Path(args.out).resolve()
    cfg_dir = out_root / "data" / "config"
    gen_dir = cfg_dir / "generated"
    cfg_dir.mkdir(parents=True, exist_ok=True)
    gen_dir.mkdir(parents=True, exist_ok=True)

    store = LuaTableStore()
    print(f"[1/4] Scanning encrypted Lua tables inside APK: {apk_path}")
    n_apk = store.load_from_apk(apk_path)
    print(f"      Identified {n_apk} *_Xls Lua tables from APK.")

    hotfix_dir: Optional[Path] = None
    if args.hotfix_dir:
        hotfix_dir = Path(args.hotfix_dir).resolve()
        if not hotfix_dir.is_dir():
            print(f"ERROR: --hotfix-dir not found: {hotfix_dir}", file=sys.stderr)
            return 1
    else:
        auto_hf = out_root / "cdn" / "go.OtakuGames.ArteryGear.bilibili" / "files" / "ag_game"
        if (auto_hf / "Data").is_dir():
            hotfix_dir = auto_hf
            print(f"      Auto-detected hotfix data pack under --out: {hotfix_dir}")

    if hotfix_dir is not None:
        n_hf = store.load_from_hotfix_dir(hotfix_dir)
        print(f"      Overlaid {n_hf} *_Xls Lua tables from hotfix dir: {hotfix_dir}")

    if args.lua_dir:
        lua_dir = Path(args.lua_dir).resolve()
        n_ld = store.load_from_plain_lua_dir(lua_dir)
        print(f"      Overlaid {n_ld} *_Xls Lua tables from lua dir: {lua_dir}")

    if args.generated_only:
        print(f"[2/4] --generated-only set: preserving existing JSON/Lua files under {cfg_dir}")
    else:
        print(f"[2/4] Converting required Lua Excel tables -> {cfg_dir}")
        json_written = 0
        for tbl_name in sorted(SERVER_JSON_TABLES):
            if tbl_name not in store.raw_texts:
                continue
            parsed = store.get(tbl_name)
            if tbl_name == "GoodsData_Xls":
                # Normalize comma-separated string stagId (e.g. "1501,1501,...") to its first int;
                # full multi-tier list is enriched from GoodsData_Xls.lua at runtime.
                for row in parsed.values():
                    if isinstance(row, dict) and isinstance(row.get("stagId"), str):
                        parts = [p.strip() for p in row["stagId"].split(",") if p.strip()]
                        row["stagId"] = as_int(parts[0]) if parts else 0
            write_json(cfg_dir / f"{tbl_name}.json", parsed)
            json_written += 1

        lua_written = 0
        for tbl_name in sorted(RUNTIME_LUA_TABLES):
            raw_txt = store.raw_texts.get(tbl_name)
            if raw_txt is None:
                continue
            (cfg_dir / f"{tbl_name}.lua").write_text(raw_txt, encoding="utf-8")
            lua_written += 1

        # Write derived helper JSONs in data/config/
        write_json(cfg_dir / "ChapterData_chapterChest.json", build_chapter_chest_index(store))
        hb_groups, sup_groups = build_handbook_unlock_groups(store)
        write_json(cfg_dir / "HandbookUnlockGroup_Xls.json", hb_groups)
        write_json(cfg_dir / "SupportHandbookGroup_Xls.json", sup_groups)
        print(f"      Wrote {json_written} JSON tables + {lua_written} runtime Lua tables + 3 derived index JSONs.")

    print(f"[3/4] Generating all 10 external derived tables -> {gen_dir}")
    generated_payloads = {
        "activity_full_tables": build_activity_full_tables(store),
        "handbook_favor_voice": build_handbook_favor_voice(store),
        "mothership_support_tables": build_mothership_support_tables(store),
        "shop_fashion_tables": build_shop_fashion_tables(store),
        "story_drop_tables": build_story_drop_tables(store),
        "systems_full_tables": build_systems_full_tables(store),
        "item_domain_tables": build_item_domain_tables(store),
        "profile_tables": build_profile_tables(store),
        "currency_catalog": build_currency_catalog(store),
        "gm_catalog_translations": build_gm_catalog_translations(store),
    }
    for name, payload in generated_payloads.items():
        out_file = gen_dir / f"{name}.json.gz"
        write_json_gz(out_file, payload)
        print(f"      generated/{name}.json.gz ({out_file.stat().st_size:,} B)")

    print("[4/4] Setting up CDN version stub & optional GM icons...")
    ensure_minimal_cdn(out_root, hotfix_dir)
    if args.extract_icons:
        extract_gm_icons_from_apk(apk_path, hotfix_dir, out_root / "data" / "gm" / "icons.zip")

    elapsed = time.time() - t0
    print(f"\nDONE in {elapsed:.1f}s! Server data is ready under: {out_root / 'data'}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
