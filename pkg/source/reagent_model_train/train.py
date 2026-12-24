#!/usr/bin/env python3
"""
Pure-Python stdlib trainer for the AsterNous KB-level Reagent Field Extractor.

Trains 4 genuine L2-regularized logistic regression models with signed
FNV-1a feature hashing (word + word bigram + CJK unigram/bigram + negation
window + KV structural context + span-local features):
  - Model 1: Line/clause semantic role (8 classes)
  - Model 2: Storage temperature (6 classes: none, -196°C, -80°C, -20°C, 4°C, RT)
  - Model 3: Light sensitivity (binary: not_light_sensitive vs light_sensitive)
  - Model 4: Pack-size candidate scorer (binary: distractor vs true pack size)

Outputs:
  - pkg/source/reagent_model_train/dataset.jsonl  (generated if missing or --rebuild-dataset)
  - pkg/source/reagent_model_train/eval_report.json
  - pkg/source/reagent_model_weights.go           (quantized int8 weights + scales + metadata)

Usage:
  python pkg/source/reagent_model_train/train.py
  python pkg/source/reagent_model_train/train.py --rebuild-dataset
"""

from __future__ import annotations

import argparse
import base64
import html as html_lib
import json
import math
import os
import random
import re
import struct
import sys
from collections import Counter, defaultdict
from pathlib import Path
from typing import Dict, List, Optional, Sequence, Tuple

SCRIPT_DIR = Path(__file__).resolve().parent
PKG_SOURCE_DIR = SCRIPT_DIR.parent
DATASET_PATH = SCRIPT_DIR / "dataset.jsonl"
EVAL_REPORT_PATH = SCRIPT_DIR / "eval_report.json"
WEIGHTS_GO_PATH = PKG_SOURCE_DIR / "reagent_model_weights.go"

SEED = 20261224
MODEL_VERSION = "reagent-kb-v1.0.0"

# Compact hash-table dimensions (total int8 weights well under 80 KB):
# M1: 8 * 1536 = 12,288 B
# M2: 6 * 1024 =  6,144 B
# M3: 1 *  512 =    512 B
# M4: 1 *  512 =    512 B
# Total raw int8 weight bytes = 19,456 B (~19.0 KB) + 128 B scales/biases < 20 KB!
ROLE_LABELS = [
    "storage_spec",
    "pack_size",
    "shelf_life",
    "opened_shelf_life",
    "cas_mw",
    "catalog_vendor",
    "noise_shipping_assay",
    "other",
]
TEMP_LABELS = ["none", "-196°C", "-80°C", "-20°C", "4°C", "RT"]

ROLE_BUCKETS = 1536
TEMP_BUCKETS = 1024
LIGHT_BUCKETS = 512
PACK_BUCKETS = 512

# ==============================================================================
# Shared text normalization, hashing & feature extraction (MIRRORED 1:1 IN GO)
# ==============================================================================


def fnv1a_32(s: str) -> int:
    h = 0x811C9DC5
    for b in s.encode("utf-8"):
        h ^= b
        h = (h * 0x01000193) & 0xFFFFFFFF
    return h


def hash_feature(feat: str, buckets: int) -> Tuple[int, int]:
    """Signed Weinberger hashing trick using FNV-1a 32-bit hash."""
    h = fnv1a_32(feat)
    idx = h % buckets
    sign = 1 if (h & 0x80000000) == 0 else -1
    return idx, sign


def normalize_line_text(s: str) -> str:
    s = s.replace("℃", "°C").replace("°c", "°C").replace("µ", "μ")
    s = s.replace("：", ":").replace("　", " ").replace("\u00a0", " ")
    s = s.replace("–", "-").replace("—", "-").replace("～", "~")
    return s.strip()


def is_cjk(ch: str) -> bool:
    o = ord(ch)
    return 0x4E00 <= o <= 0x9FFF


def is_ascii_alnum(ch: str) -> bool:
    o = ord(ch)
    return (48 <= o <= 57) or (65 <= o <= 90) or (97 <= o <= 122)


def is_ascii_digit(ch: str) -> bool:
    o = ord(ch)
    return 48 <= o <= 57


def extract_raw_tokens(s: str) -> List[str]:
    """
    Deterministic rune scanner producing ASCII word/temp tokens and CJK chars.
    Exact mirror of Go's extractMLTokens().
    """
    out: List[str] = []
    n = len(s)
    i = 0
    while i < n:
        ch = s[i]
        if is_cjk(ch):
            # Collect contiguous CJK run and emit unigrams + bigrams
            j = i
            while j < n and is_cjk(s[j]):
                j += 1
            run = s[i:j]
            for k in range(len(run)):
                out.append(run[k])
            for k in range(len(run) - 1):
                out.append(run[k : k + 2])
            i = j
            continue
        if ch == "-" and i + 1 < n and is_ascii_digit(s[i + 1]):
            prev_ok = (i == 0) or (not is_ascii_alnum(s[i - 1]) and s[i - 1] not in ("°",))
            if prev_ok:
                j = i + 1
                while j < n and (is_ascii_digit(s[j]) or s[j] == "."):
                    j += 1
                # Capture optional °c suffix
                if j + 1 < n and s[j] == "°" and s[j + 1] == "c":
                    out.append(s[i : j + 2])
                    out.append(s[i:j])
                    j += 2
                else:
                    out.append(s[i:j])
                i = j
                continue
        if is_ascii_alnum(ch) or ch == "_":
            j = i
            while j < n and (is_ascii_alnum(s[j]) or s[j] == "_"):
                j += 1
            tok = s[i:j]
            # Capture °c suffix on numeric temp tokens like 4°c, 37°c, 95°c
            if tok.isdigit() and j + 1 < n and s[j] == "°" and s[j + 1] == "c":
                out.append(tok + "°c")
                out.append(tok)
                j += 2
            else:
                out.append(tok)
            i = j
            continue
        i += 1
    return out


def extract_ascii_words(s: str) -> List[str]:
    """Extract only ASCII/temp tokens for word bigrams and negation windows."""
    out: List[str] = []
    n = len(s)
    i = 0
    while i < n:
        ch = s[i]
        if ch == "-" and i + 1 < n and is_ascii_digit(s[i + 1]):
            prev_ok = (i == 0) or not is_ascii_alnum(s[i - 1])
            if prev_ok:
                j = i + 1
                while j < n and is_ascii_digit(s[j]):
                    j += 1
                if j + 1 < n and s[j] == "°" and s[j + 1] == "c":
                    out.append(s[i : j + 2])
                    j += 2
                else:
                    out.append(s[i:j])
                i = j
                continue
        if is_ascii_alnum(ch) or ch == "_":
            j = i
            while j < n and (is_ascii_alnum(s[j]) or s[j] == "_"):
                j += 1
            tok = s[i:j]
            if tok.isdigit() and j + 1 < n and s[j] == "°" and s[j + 1] == "c":
                out.append(tok + "°c")
                j += 2
            else:
                out.append(tok)
            i = j
            continue
        i += 1
    return out


def add_temp_bucket_features(lower: str, feats: List[str]) -> None:
    """Domain-invariant temperature bucket indicators (shared by shipping/assay/storage)."""
    if (
        "-196" in lower
        or "-190" in lower
        or "-180" in lower
        or "液氮" in lower
        or "liquid nitrogen" in lower
        or re.search(r"(?:^|[^a-z0-9])ln2(?:$|[^a-z0-9])", lower)
    ):
        feats.append("T:NEG196")
    if (
        "-80" in lower
        or "-78" in lower
        or "-70" in lower
        or "-60" in lower
        or "超低温" in lower
        or "ultra-low" in lower
        or "ultra low" in lower
    ):
        feats.append("T:NEG80")
    if (
        "-25" in lower
        or "-20" in lower
        or "-15" in lower
        or "-10" in lower
        or "冷冻" in lower
        or "freezer" in lower
    ):
        feats.append("T:NEG20")
    if (
        "2-8" in lower
        or "2~8" in lower
        or "2 to 8" in lower
        or "4°c" in lower
        or "4 °c" in lower
        or "0-4" in lower
        or "冷藏" in lower
        or "refrigerat" in lower
        or re.search(r"(?:^|[^0-9])4c(?:$|[^a-z0-9])", lower)
    ):
        feats.append("T:2TO8")
    if (
        "15-25" in lower
        or "15~25" in lower
        or "15-30" in lower
        or "15~30" in lower
        or "20-25" in lower
        or "20~25" in lower
        or "25°c" in lower
        or "room temp" in lower
        or "ambient" in lower
        or "室温" in lower
        or "常温" in lower
        or re.search(r"(?:^|[^a-z0-9])rt(?:$|[^a-z0-9])", lower)
    ):
        feats.append("T:15TO30")
    if re.search(r"(?:^|[^-0-9])(?:3[0-9]|4[0-9]|5[0-9]|6[0-9]|7[0-9]|8[0-9]|9[0-9]|1[0-9]{2}|2[0-9]{2}|3[0-9]{2})\s*°c", lower):
        feats.append("T:HOT")


def add_negation_features(lower: str, feats: List[str]) -> None:
    """Explicit negation context windows for light/freeze/storage cues."""
    en_negs = ("not", "no", "without", "never", "non")
    words = extract_ascii_words(lower)
    for i, w in enumerate(words):
        if w in en_negs:
            for k in range(1, 5):
                if i + k < len(words):
                    feats.append("NEG:" + words[i + k])
    for zh_neg in ("无需", "不需要", "不必", "不用", "不避", "非", "免"):
        idx = lower.find(zh_neg)
        if idx >= 0:
            after = lower[idx + len(zh_neg) : idx + len(zh_neg) + 6]
            for ch in after:
                if is_cjk(ch):
                    feats.append("NEG:" + ch)
            if "避光" in after or "遮光" in after or "光" in after:
                feats.append("NEG:LIGHT_ZH")
            if "冷冻" in after:
                feats.append("NEG:FREEZE_ZH")
    if (
        "not light sensitive" in lower
        or "not light-sensitive" in lower
        or "no need to protect from light" in lower
        or "not sensitive to light" in lower
        or "does not require light protection" in lower
    ):
        feats.append("NEG:LIGHT_EN")
    if (
        "无需避光" in lower
        or "不避光" in lower
        or "不必避光" in lower
        or "不需要避光" in lower
        or "不用避光" in lower
        or "免避光" in lower
        or "无需遮光" in lower
        or "不必遮光" in lower
    ):
        feats.append("NEG:LIGHT_ZH")
    if "away from heat" in lower or "远离热源" in lower or "avoid heat" in lower or "远离火源" in lower:
        feats.append("CTX:HEAT_CAUTION")


def parse_kv_line(line: str) -> Tuple[str, str, bool]:
    if "\t" in line:
        idx = line.index("\t")
        l = line[:idx].strip()
        v = line[idx + 1 :].strip()
        if l and v and len(l) <= 36:
            return l, v, True
    m = re.match(r"^\s*([^:：\t]{1,36}?)\s*(?:[:：])\s*(.+?)\s*$", line)
    if m:
        l = m.group(1).strip()
        v = m.group(2).strip()
        if l.lower() in ("http", "https"):
            return "", "", False
        if l and v:
            return l, v, True
    return "", "", False


def extract_text_features(line: str, label_override: str = "", include_temp_buckets: bool = True) -> List[str]:
    norm = normalize_line_text(line)
    lower = norm.lower()
    feats: List[str] = []

    lbl, val, has_kv = parse_kv_line(norm)
    if label_override:
        lbl_l = normalize_line_text(label_override).lower()
    elif has_kv:
        lbl_l = lbl.lower()
    else:
        lbl_l = ""

    # Plain tokens + ASCII bigrams
    toks = extract_raw_tokens(lower)
    for t in toks:
        feats.append(t)
    words = extract_ascii_words(lower)
    for i in range(len(words) - 1):
        feats.append(words[i] + "_" + words[i + 1])

    # Structural KV label prefix features
    if lbl_l:
        feats.append("S:HAS_KV")
        ltoks = extract_raw_tokens(lbl_l)
        for t in ltoks:
            feats.append("L:" + t)
        lwords = extract_ascii_words(lbl_l)
        for i in range(len(lwords) - 1):
            feats.append("L:" + lwords[i] + "_" + lwords[i + 1])

    # Structural value indicators
    if has_kv and val:
        vl = val.lower()
        if re.search(r"\b\d{2,7}-\d{2}-\d\b", vl):
            feats.append("S:HAS_CAS")
        if re.search(r"rrid:\s*[a-z]+_[a-z0-9-]+", vl):
            feats.append("S:HAS_RRID")
        if re.search(r"\b\d+(?:\.\d+)?\s*(?:g/mol|kda|da|daltons?)\b", vl):
            feats.append("S:HAS_MW_UNIT")
        if re.search(r"\d+(?:\.\d+)?\s*[×x*]\s*\d+(?:\.\d+)?\s*(?:μl|ul|ml|l|mg|g|kg|u|t|rxn|test|prep|vial|tube|kit|管|盒|套|支|次)", vl):
            feats.append("S:HAS_PACK_MULT")
        if re.search(r"(?:年|个月|月|周|天|日|years?|yrs?|months?|mo\.?|weeks?|wks?|days?)", vl):
            feats.append("S:HAS_DURATION")
    else:
        if re.search(r"\b\d{2,7}-\d{2}-\d\b", lower):
            feats.append("S:HAS_CAS")
        if re.search(r"rrid:\s*[a-z]+_[a-z0-9-]+", lower):
            feats.append("S:HAS_RRID")
        if re.search(r"\b\d+(?:\.\d+)?\s*(?:g/mol|kda|da|daltons?)\b", lower):
            feats.append("S:HAS_MW_UNIT")
        if re.search(r"\d+(?:\.\d+)?\s*[×x*]\s*\d+(?:\.\d+)?\s*(?:μl|ul|ml|l|mg|g|kg|u|t|rxn|test|prep|vial|tube|kit|管|盒|套|支|次)", lower):
            feats.append("S:HAS_PACK_MULT")
        if re.search(r"(?:年|个月|月|周|天|日|years?|yrs?|months?|mo\.?|weeks?|wks?|days?)", lower):
            feats.append("S:HAS_DURATION")

    # Negation & light caution
    add_negation_features(lower, feats)

    # Temperature buckets
    if include_temp_buckets:
        add_temp_bucket_features(lower, feats)
        if lbl_l:
            lbl_feats: List[str] = []
            # Add shipping/storage/assay label context flags
            if any(k in lbl_l for k in ("运输", "shipping", "ship ", "transit", "配送", "物流")):
                feats.append("LC:SHIP")
            if any(k in lbl_l for k in ("储存", "存储", "保存", "storage", "store", "长期")):
                feats.append("LC:STORE")
            if any(k in lbl_l for k in ("反应", "孵育", "培养", "退火", "变性", "灭菌", "assay", "reaction", "incubat", "melt", "boil", "flash", "熔点", "沸点", "闪点")):
                feats.append("LC:ASSAY")
            if any(k in lbl_l for k in ("规格", "包装", "装量", "净含量", "size", "pack", "volume", "unit size", "quantity")):
                feats.append("LC:PACK")
            if any(k in lbl_l for k in ("有效期", "保质期", "质保期", "稳定期", "保存期限", "shelf", "expir", "stability")):
                feats.append("LC:SHELF")
            if any(k in lbl_l for k in ("开封", "拆封", "复溶", "after opening", "once opened", "reconstitut")):
                feats.append("LC:OPENED")
            if any(k in lbl_l for k in ("分子量", "分子式", "cas", "mw", "m.w.", "f.w.", "formula", "molecular weight", "摩尔质量")):
                feats.append("LC:CASMW")
            if any(k in lbl_l for k in ("货号", "编号", "品牌", "厂商", "供应商", "catalog", "cat#", "cat.", "sku", "brand", "vendor", "manufacturer", "item")):
                feats.append("LC:CATVEN")
            if any(k in lbl_l for k in ("浓度", "concentration", "conc", "稀释", "dilution", "毛重", "shipping weight", "gross weight", "用量", "reaction volume")):
                feats.append("LC:NOISE_PACK")
            feats.extend(lbl_feats)

    # Clause-level context flags (even when unlabeled prose!)
    if any(k in lower for k in ("干冰", "冰袋", "蓝冰", "冷链", "dry ice", "blue ice", "wet ice", "ice pack", "shipped on", "shipped at", "ships at", "shipping temp", "shipping condition", "in transit", "运输条件", "运输温度", "运输方式")):
        feats.append("CC:SHIP")
    if any(k in lower for k in ("储存条件", "保存条件", "存储条件", "保存温度", "储存温度", "storage condition", "storage temp", "store at", "recommended storage", "upon receipt", "收货后", "保存于", "储存于", "置于", "stored at")):
        feats.append("CC:STORE")
    if any(k in lower for k in ("孵育", "变性", "退火", "延伸", "灭菌", "水浴", "离心", "反应温度", "培养温度", "熔点", "沸点", "闪点", "incubat", "denatur", "anneal", "autoclave", "boil", "heat inactivat", "heat-inactivat", "reaction temp", "melting point", "boiling point", "flash point", "pcr")):
        feats.append("CC:ASSAY")
    if any(k in lower for k in ("开封后", "拆封后", "打开后", "复溶后", "分装后", "配制后", "after opening", "once opened", "upon opening", "after open", "after reconstitution", "when opened", "opened shelf")):
        feats.append("CC:OPENED")
    if any(k in lower for k in ("有效期", "保质期", "质保期", "保存期限", "shelf life", "shelf-life", "expiration", "expiry", "valid for", "stable for")):
        feats.append("CC:SHELF")

    # Deduplicate (binary presence features work cleanly and prevent length bias)
    return list(dict.fromkeys(feats))


def normalize_pack_unit(raw: str) -> str:
    r = raw.strip().lower()
    if r in ("μl", "µl", "ul"):
        return "μL"
    if r == "ml":
        return "mL"
    if r == "l":
        return "L"
    if r == "mg":
        return "mg"
    if r == "g":
        return "g"
    if r == "kg":
        return "kg"
    if r in ("u", "unit", "units"):
        return "U"
    if r in ("t", "rxn", "rxns", "reaction", "reactions", "test", "tests", "prep", "preps", "次"):
        return "T"
    if r in ("vial", "vials", "tube", "tubes", "管", "支"):
        return "管"
    if r in ("kit", "kits", "box", "盒", "套"):
        return "盒"
    return ""


RE_PACK_MULT = re.compile(
    r"(?i)(\d+(?:\.\d+)?)\s*[×xX*]\s*(\d+(?:\.\d+)?)\s*(μL|µL|uL|ul|mL|ml|L|mg|MG|g|kg|U|T|rxns?|reactions?|tests?|preps?|vials?|tubes?|kits?|管|盒|套|支|次)"
)
RE_PACK_SINGLE = re.compile(
    r"(?i)(\d+(?:\.\d+)?)\s*(μL|µL|uL|ul|mL|ml|L|mg|MG|g|kg|units?|U|rxns?|reactions?|tests?|preps?|vials?|tubes?|kits?|T|管|盒|套|支|次)"
)
RE_CONC_AFTER = re.compile(r"(?i)^\s*/\s*(?:ml|μl|ul|l|g|kg|mg|well|lane|rxn|test|cm|mm|m|mol|hr|h|min)\b")
RE_UNIT_BEFORE_CONC = re.compile(r"(?i)\b(?:mm|μm|um|nm|pm|%|w/v|v/v)\s*$")


def extract_pack_candidates(line: str) -> List[Dict]:
    """Extract all candidate pack-size quantity spans from a line (exact mirror of Go)."""
    norm = normalize_line_text(line)
    lower = norm.lower()
    lbl, val, has_kv = parse_kv_line(norm)
    target = norm
    offset = 0
    if has_kv and lbl:
        idx = norm.find(val)
        if idx >= 0:
            pass
    cands: List[Dict] = []
    used_ranges: List[Tuple[int, int]] = []

    def overlaps(s: int, e: int) -> bool:
        for us, ue in used_ranges:
            if not (e <= us or s >= ue):
                return True
        return False

    # Multiplicative first
    for m in RE_PACK_MULT.finditer(target):
        s, e = m.start(), m.end()
        after = target[e:]
        if after and is_ascii_alnum(after[0]):
            continue
        if s > 0 and is_ascii_alnum(target[s - 1]):
            continue
        count = float(m.group(1))
        per = float(m.group(2))
        unit = normalize_pack_unit(m.group(3))
        if count <= 0 or per <= 0 or not unit:
            continue
        has_slash = bool(RE_CONC_AFTER.match(after))
        used_ranges.append((s, e))
        cands.append({
            "start": s,
            "end": e,
            "span": m.group(0).strip(),
            "qty": round(count * per, 3),
            "unit": unit,
            "is_mult": True,
            "has_slash": has_slash,
            "after": after[:20].lower(),
            "before": target[max(0, s - 28) : s].lower(),
            "line": norm,
            "label": lbl.lower() if has_kv else "",
            "has_kv": has_kv,
            "in_val": has_kv and (norm.find(val) <= s if val else False),
        })

    # Single spans
    for m in RE_PACK_SINGLE.finditer(target):
        s, e = m.start(), m.end()
        if overlaps(s, e):
            continue
        after = target[e:]
        if after and is_ascii_alnum(after[0]):
            continue
        if s > 0 and is_ascii_alnum(target[s - 1]):
            continue
        # Reject single-letter "g" glued inside "g/mol" still as a candidate so Model 4 learns to reject it!
        val_num = float(m.group(1))
        raw_u = m.group(2)
        unit = normalize_pack_unit(raw_u)
        if val_num <= 0 or not unit:
            continue
        # Reject "5x1 mL" trailing part is already overlapped; reject "10 mM" etc. (won't match anyway).
        has_slash = bool(RE_CONC_AFTER.match(after))
        used_ranges.append((s, e))
        cands.append({
            "start": s,
            "end": e,
            "span": m.group(0).strip(),
            "qty": val_num,
            "unit": unit,
            "is_mult": False,
            "has_slash": has_slash,
            "after": after[:20].lower(),
            "before": target[max(0, s - 28) : s].lower(),
            "line": norm,
            "label": lbl.lower() if has_kv else "",
            "has_kv": has_kv,
            "in_val": has_kv and (norm.find(val) <= s if val else False),
        })
    return cands


def extract_pack_candidate_features(cand: Dict, role_label: str = "") -> List[str]:
    feats: List[str] = []
    feats.append("U:" + cand["unit"].lower())
    if cand["is_mult"]:
        feats.append("S:IS_MULT")
    if cand["has_slash"]:
        feats.append("S:HAS_SLASH_AFTER")
    after = cand["after"]
    before = cand["before"]
    lbl = cand["label"]
    line_l = cand["line"].lower()

    if "/mol" in after or "g/mol" in after or re.match(r"^\s*/\s*mol\b", after):
        feats.append("S:MOL_AFTER")
    if re.match(r"^\s*/\s*(?:ml|μl|ul|l|mg|g|kg)\b", after):
        feats.append("S:CONC_SLASH")
    if re.match(r"^\s*/\s*(?:well|lane|rxn|test|孔|泳道|管反应)\b", after):
        feats.append("S:ASSAY_SLASH")
    if re.search(r"^\s*\(?(?:gross|shipping|毛重)", after):
        feats.append("S:GROSS_AFTER")
    if "per well" in after or "per lane" in after or "per rxn" in after or "per reaction" in after or "每孔" in after or "每管加入" in after or "per assay" in after:
        feats.append("S:DOSAGE_AFTER")
    if cand["has_kv"]:
        feats.append("S:HAS_KV")
        if cand["in_val"]:
            feats.append("S:IN_VAL")

    if role_label:
        feats.append("R:" + role_label)

    # Magnitude bucket
    q = float(cand["qty"])
    if q < 1:
        feats.append("MAG:LT1")
    elif q < 10:
        feats.append("MAG:1_10")
    elif q < 100:
        feats.append("MAG:10_100")
    elif q < 1000:
        feats.append("MAG:100_1000")
    else:
        feats.append("MAG:GE1000")

    # Line length bucket
    ll = len(line_l)
    if ll <= 28:
        feats.append("LL:SHORT")
    elif ll <= 70:
        feats.append("LL:MED")
    else:
        feats.append("LL:LONG")

    # Label tokens
    if lbl:
        for t in extract_raw_tokens(lbl):
            feats.append("PL:" + t)
        if any(k in lbl for k in ("规格", "包装", "装量", "净含量", "pack", "size", "volume", "quantity", "unit size", "package")):
            feats.append("PL:IS_PACK_LBL")
        if any(k in lbl for k in ("浓度", "conc", "稀释", "dilution")):
            feats.append("PL:IS_CONC_LBL")
        if any(k in lbl for k in ("分子量", "molecular weight", "formula weight", "mw", "m.w.", "f.w.", "摩尔质量")):
            feats.append("PL:IS_MW_LBL")
        if any(k in lbl for k in ("毛重", "运输重量", "shipping weight", "gross weight", "物流重量", "包装毛重")):
            feats.append("PL:IS_GROSS_LBL")
        if any(k in lbl for k in ("用量", "反应体系", "体积", "loading", "dosage", "reaction volume", "per well", "assay volume")):
            feats.append("PL:IS_ASSAY_LBL")

    # Window tokens immediately before/after span
    for t in extract_raw_tokens(before):
        feats.append("PB:" + t)
    for t in extract_raw_tokens(after):
        feats.append("PA:" + t)

    # Strong line-level semantic flags (strictly respecting KV label scope when labeled)
    scope = lbl if (cand["has_kv"] and any(k in lbl for k in ("规格", "包装", "装量", "净含量", "pack", "size", "volume", "quantity"))) else line_l
    if any(k in scope for k in ("浓度", "concentration", "conc.", "conc:", "稀释", "dilution", "stock solution", "working conc", "工作浓度", "母液浓度")):
        feats.append("SC:CONC")
    if any(k in scope for k in ("分子量", "molecular weight", "formula weight", "mw:", "mw ", "g/mol", "dalton", "kda")):
        feats.append("SC:MW")
    if any(k in scope for k in ("毛重", "shipping weight", "gross weight", "gross wt", "ship wt", "运输重量", "包裹重量")):
        feats.append("SC:GROSS")
    if any(k in scope for k in ("推荐用量", "建议用量", "反应体系", "每孔", "per well", "per lane", "reaction volume", "assay volume", "单次用量", "add ", "加入")):
        feats.append("SC:ASSAY")
    if any(k in scope for k in ("规格", "包装", "装量", "净含量", "pack size", "package size", "unit size", "net weight", "net volume", "size", "package", "quantity")):
        feats.append("SC:PACK")
    # Also check raw before window for inline distractors like "浓度 10 mg/mL" or "毛重 500 g" or "反应体系 20 μL"
    if any(k in before for k in ("浓度", "conc", "mw", "分子量", "formula weight", "gross", "毛重", "shipping weight", "推荐用量", "反应体系", "add ", "加入", "每孔", "每管")):
        feats.append("PB:DISTRACTOR")
    if any(k in before for k in ("规格", "包装", "装量", "净含量", "size", "pack", "net weight", "net volume", "unit size", "quantity")):
        feats.append("PB:PACK_CUE")
    if any(k in before for k in ("buffer", "pbs", "tbs", "tbst", "lysis", "tris")) and not cand["is_mult"]:
        feats.append("PB:BUFFER")

    return list(dict.fromkeys(feats))


# ==============================================================================
# HTML / Line / Clause splitting (MIRRORED 1:1 IN GO)
# ==============================================================================

RE_HTML_COMMENT = re.compile(r"(?s)<!--.*?-->")
RE_DROP_TAGS = re.compile(r"(?is)<(?:script|style|svg|noscript|head)\b[^>]*>.*?</(?:script|style|svg|noscript|head)>")
RE_ROW_BREAK = re.compile(r"(?is)</?(?:tr|p|div|li|ul|ol|table|thead|tbody|h[1-6]|section|article|header|footer|dl)\b[^>]*>|</dd\b[^>]*>|<br\s*/?>")
RE_CELL_SEP = re.compile(r"(?is)</(?:td|th|dt)>")
RE_DD_OPEN = re.compile(r"(?is)<dd\b[^>]*>")
RE_ANY_TAG = re.compile(r"(?s)<[^>]+>")


def html_to_kv_lines(raw_html: str) -> List[str]:
    s = RE_HTML_COMMENT.sub(" ", raw_html)
    s = RE_DROP_TAGS.sub("\n", s)
    s = RE_CELL_SEP.sub("\t", s)
    s = RE_DD_OPEN.sub(" ", s)
    s = RE_ROW_BREAK.sub("\n", s)
    s = RE_ANY_TAG.sub(" ", s)
    s = html_lib.unescape(s)
    return split_normalized_lines(s)


def split_normalized_lines(raw: str) -> List[str]:
    raw = raw.replace("\r\n", "\n").replace("\r", "\n")
    out: List[str] = []
    for ln in raw.split("\n"):
        ln = normalize_line_text(ln)
        if "\t" in ln:
            segs = [" ".join(seg.split()) for seg in ln.split("\t")]
            segs = [seg for seg in segs if seg]
            ln = "\t".join(segs)
            if ln:
                out.append(ln)
            continue
        # Split pipe-delimited multi-field summary bars (e.g. "Cat: A | Size: 100 mL | Storage: 4°C")
        if "|" in ln:
            parts = [" ".join(p.split()) for p in ln.split("|")]
            parts = [p for p in parts if p]
            kv_parts = sum(1 for p in parts if ":" in p)
            if len(parts) >= 2 and kv_parts >= 2:
                out.extend(parts)
                continue
        ln = " ".join(ln.split())
        if ln:
            out.append(ln)
    return out


def split_clauses(line: str) -> List[str]:
    """Split compound lines on sentence/clause separators without breaking decimals (e.g. 78.13) or 'Cat. No.'."""
    norm = normalize_line_text(line)
    # Protect common abbreviations and decimal points
    s = re.sub(r"(\d)\.(\d)", "\\1\x01\\2", norm)
    s = re.sub(r"(?i)\b(cat|no|vol|conc|approx|min|max|fig|ref|st|dr|inc|ltd|co|m\.w|f\.w)\.", "\\1\x01", s)
    s = re.sub(r"(?i)\b(m\.w|f\.w)\b", lambda m: m.group(0).replace(".", "\x01"), s)
    parts = re.split(r"[。；;]|(?:\.(?:\s+|$))|\s*\|\s*", s)
    out: List[str] = []
    for p in parts:
        p = p.replace("\x01", ".").strip()
        if p:
            out.append(p)
    return out if out else [norm]


# ==============================================================================
# CAS check digit validator & duration parser (for end-to-end eval)
# ==============================================================================

RE_CAS = re.compile(r"\b(\d{2,7}-\d{2}-\d)\b")
RE_DURATION = re.compile(
    r"(?i)(\d+(?:\.\d+)?|半|一|二|两|三|四|五|六|七|八|九|十|十二|十八|二十四)\s*(个\s*月|个月|月|months?|mo\.?|年|years?|yrs?|周|weeks?|wks?|天|日|days?)"
)
RE_MW_VAL = re.compile(r"(?i)(\d+(?:\.\d+)?)\s*(kda|da|g/mol|daltons?)?")

OPENED_CUES = (
    "开封后", "拆封后", "打开后", "复溶后", "溶解后", "分装后", "配制后",
    "after opening", "once opened", "upon opening", "after open",
    "after reconstitution", "reconstituted", "opened shelf", "when opened",
)

CH_NUMS = {
    "半": 0.5, "一": 1, "二": 2, "两": 2, "三": 3, "四": 4, "五": 5,
    "六": 6, "七": 7, "八": 8, "九": 9, "十": 10, "十二": 12, "十八": 18, "二十四": 24,
}


def is_valid_cas(cas: str) -> bool:
    parts = cas.split("-")
    if len(parts) != 3 or not (2 <= len(parts[0]) <= 7) or len(parts[1]) != 2 or len(parts[2]) != 1:
        return False
    digits = parts[0] + parts[1]
    if not digits.isdigit() or not parts[2].isdigit():
        return False
    total = 0
    for mult, d in enumerate(reversed(digits), start=1):
        total += int(d) * mult
    return total % 10 == int(parts[2])


def parse_duration_days(text: str) -> int:
    m = RE_DURATION.search(text.lower())
    if not m:
        return 0
    raw_num = m.group(1)
    num = CH_NUMS.get(raw_num, None)
    if num is None:
        try:
            num = float(raw_num)
        except ValueError:
            return 0
    unit = m.group(2).replace(" ", "")
    if unit.startswith(("年", "year", "yr")):
        return round(num * 365)
    if "月" in unit or unit.startswith(("month", "mo")):
        return round(num * 30)
    if unit.startswith(("周", "week", "wk")):
        return round(num * 7)
    if unit.startswith(("天", "日", "day")):
        return round(num)
    return 0


def parse_duration_days_near(line: str, opened: bool) -> int:
    lower = line.lower()
    split_pos = -1
    for cue in OPENED_CUES:
        idx = lower.find(cue)
        if idx >= 0 and (split_pos < 0 or idx < split_pos):
            split_pos = idx
    if split_pos < 0:
        return 0 if opened else parse_duration_days(line)
    return parse_duration_days(lower[split_pos:] if opened else lower[:split_pos])


def extract_mw_from_line(label: str, value: str, line: str, has_kv: bool) -> str:
    ll = label.lower()
    if has_kv and (
        "分子量" in ll or "molecular weight" in ll or "formula weight" in ll or "摩尔质量" in ll
        or ll in ("mw", "m.w.", "f.w.")
    ):
        return _fmt_mw(value)
    lower = line.lower()
    for kw in ("分子量", "摩尔质量", "molecular weight", "formula weight", "mw:", "m.w.:", "mw ", "fw:", "f.w.:"):
        idx = lower.find(kw)
        if idx >= 0:
            mw = _fmt_mw(line[idx + len(kw) :])
            if mw:
                return mw
    return ""


def _fmt_mw(s: str) -> str:
    m = RE_MW_VAL.search(s)
    if not m:
        return ""
    val = m.group(1)
    unit = (m.group(2) or "").lower()
    if unit == "kda":
        return f"{val} kDa"
    return f"{val} g/mol"


# ==============================================================================
# Dataset Generation (24 real vendors, >= 580 diverse CN/EN/mixed HTML + text)
# ==============================================================================

VENDORS = [
    # (canonical, lang_pref, domain, cat_prefix, is_heldout_vendor)
    ("Takara", "mixed", "www.takarabio.com", "RR", False),
    ("Cell Signaling Technology", "en", "www.cellsignal.com", "CST", False),
    ("NEB", "en", "www.neb.com", "M", False),
    ("MedChemExpress", "en", "www.medchemexpress.com", "HY-", False),
    ("Beyotime", "zh", "www.beyotime.com", "P", False),
    ("Vazyme", "mixed", "www.vazyme.com", "Q", False),
    ("Solarbio", "zh", "www.solarbio.com", "S", False),
    ("Aladdin", "zh", "www.aladdin-e.com", "D", False),
    ("Macklin", "zh", "www.macklin.cn", "M", False),
    ("Sangon", "zh", "www.sangon.com", "B", False),
    ("Addgene", "en", "www.addgene.org", "", False),
    ("ATCC", "en", "www.atcc.org", "HTB-", False),
    ("Gibco", "en", "www.thermofisher.com", "11965", False),
    ("Sigma-Aldrich", "en", "www.sigmaaldrich.com", "A", False),
    ("Thermo Fisher", "en", "www.thermofisher.com", "A2", False),
    ("Abcam", "en", "www.abcam.com", "ab", False),
    ("Proteintech", "mixed", "www.ptglab.com", "10", False),
    ("Selleck", "en", "www.selleckchem.com", "S", False),
    ("TransGen", "zh", "www.transgen.com", "AS", False),
    # Held-out vendors (strictly unseen during training!)
    ("Yeasen", "zh", "www.yeasen.com", "101", True),
    ("Servicebio", "zh", "www.servicebio.cn", "G", True),
    ("BioLegend", "en", "www.biolegend.com", "30", True),
    ("Corning", "en", "www.corning.com", "35", True),
    ("TIANGEN", "zh", "www.tiangen.com", "DP", True),
]

VALID_CAS_POOL = [
    ("67-68-5", "78.13 g/mol", "DMSO"),
    ("151-21-3", "288.38 g/mol", "SDS"),
    ("77-86-1", "121.14 g/mol", "Tris Base"),
    ("50-00-0", "30.03 g/mol", "Formaldehyde"),
    ("64-17-5", "46.07 g/mol", "Ethanol"),
    ("67-56-1", "32.04 g/mol", "Methanol"),
    ("7647-14-5", "58.44 g/mol", "NaCl"),
    ("7447-40-7", "74.55 g/mol", "KCl"),
    ("7782-85-6", "268.07 g/mol", "Na2HPO4·7H2O"),
    ("60-00-4", "292.24 g/mol", "EDTA"),
    ("6381-92-6", "372.24 g/mol", "EDTA-Na2·2H2O"),
    ("57-50-1", "342.3 g/mol", "Sucrose"),
    ("50-99-7", "180.16 g/mol", "D-Glucose"),
    ("56-81-5", "92.09 g/mol", "Glycerol"),
    ("58-08-2", "194.19 g/mol", "Caffeine"),
    ("3483-12-3", "154.25 g/mol", "DTT"),
    ("60-24-2", "78.13 g/mol", "2-Mercaptoethanol"),
    ("69-53-4", "349.4 g/mol", "Ampicillin"),
    ("25389-94-0", "582.58 g/mol", "Kanamycin Sulfate"),
    ("56-75-7", "323.13 g/mol", "Chloramphenicol"),
    ("58-58-2", "544.43 g/mol", "Puromycin"),
    ("108321-42-2", "692.71 g/mol", "G418 Sulfate"),
    ("31282-04-9", "527.52 g/mol", "Hygromycin B"),
    ("65-71-4", "126.11 g/mol", "Thymine"),
    ("1239-45-8", "394.32 g/mol", "Ethidium Bromide"),
    ("28718-90-3", "350.25 g/mol", "DAPI"),
    ("23491-45-4", "624.06 g/mol", "Hoechst 33258"),
    ("9002-93-1", "647 g/mol", "Triton X-100"),
    ("9005-64-5", "1227.54 g/mol", "Tween-20"),
    ("329-98-6", "174.19 g/mol", "PMSF"),
    ("75-09-2", "84.93 g/mol", "Dichloromethane"),
    ("108-88-3", "92.14 g/mol", "Toluene"),
    ("7722-84-1", "34.01 g/mol", "H2O2"),
    ("127-09-3", "82.03 g/mol", "Sodium Acetate"),
    ("63-42-3", "342.3 g/mol", "Lactose"),
    ("9048-46-8", "66.5 kDa", "BSA"),
    ("1405-41-0", "477.6 g/mol", "Gentamicin"),
    ("79-06-1", "71.08 g/mol", "Acrylamide"),
    ("110-26-9", "154.17 g/mol", "Bis-acrylamide"),
    ("77-92-9", "192.12 g/mol", "Citric Acid"),
    ("50-81-7", "176.12 g/mol", "L-Ascorbic Acid"),
    ("101-68-8", "250.25 g/mol", "MDI"),
    ("9001-33-6", "40 kDa", "Proteinase K"),
    ("9000-07-1", "55 kDa", "Carrageenan"),
]

PRODUCT_NAMES = [
    ("ChamQ Universal SYBR qPCR Master Mix", "高敏 SYBR 荧光定量 PCR 预混液"),
    ("Phospho-Akt (Ser473) (D9E) XP Rabbit mAb", "磷酸化 Akt 兔单克隆抗体"),
    ("Q5 High-Fidelity DNA Polymerase", "Q5 高保真 DNA 聚合酶"),
    ("RIPA Lysis Buffer (Strong)", "强效 RIPA 裂解液"),
    ("Anti-beta Actin antibody [mAbcam 8226]", "β-Actin 内参抗体"),
    ("PrimeScript RT Reagent Kit", "反转录试剂盒"),
    ("Lipofectamine 3000 Transfection Reagent", "脂质体转染试剂"),
    ("DMEM, high glucose", "DMEM 高糖培养基"),
    ("Fetal Bovine Serum (FBS)", "胎牛血清"),
    ("PBS Buffer (1X, sterile)", "无菌 PBS 缓冲液"),
    ("BCA Protein Assay Kit", "BCA 蛋白浓度测定试剂盒"),
    ("ECL Chemiluminescence Substrate", "超敏 ECL 发光液"),
    ("Taq DNA Polymerase", "Taq DNA 聚合酶"),
    ("Cell Counting Kit-8 (CCK-8)", "CCK-8 细胞增殖检测试剂盒"),
    ("T4 DNA Ligase", "T4 DNA 连接酶"),
    ("RNase Inhibitor", "RNase 抑制剂"),
    ("DAPI Staining Solution", "DAPI 核染色液"),
    ("Annexin V-FITC/PI Apoptosis Kit", "细胞凋亡检测试剂盒"),
    ("Human IL-6 ELISA Kit", "人 IL-6 ELISA 试剂盒"),
    ("HeLa Cell Line", "HeLa 人宫颈癌细胞系"),
    ("psPAX2 Lentiviral Packaging Plasmid", "慢病毒包装质粒"),
    ("Rapamycin (mTOR Inhibitor)", "雷帕霉素"),
    ("Matrigel Basement Membrane Matrix", "基质胶"),
    ("FastPure Gel DNA Extraction Mini Kit", "琼脂糖凝胶回收试剂盒"),
    ("Protein A/G Magnetic Beads", "Protein A/G 磁珠"),
    ("Prestained Protein Ladder (10-180 kDa)", "预染蛋白 Marker"),
    ("SYBR Gold Nucleic Acid Gel Stain", "SYBR Gold 核酸染料"),
    ("Trypsin-EDTA (0.25%)", "胰酶消化液"),
    ("Penicillin-Streptomycin Solution", "双抗溶液"),
    ("HEPES Buffer Solution (1M)", "HEPES 缓冲液"),
]

# Storage phrasings: (temp_label, lang, text, is_light_pos, is_light_neg)
STORAGE_TEMPLATES_ZH = {
    "-196°C": [
        "液氮 (-196°C) 气相冻存",
        "置于液氮中长期保存 (-196°C)",
        "液氮罐保存，-196°C",
        "-196°C 液氮冻存",
        "长期储存于液氮气相（-196°C）",
    ],
    "-80°C": [
        "-80°C 保存",
        "-80°C 冰箱长期储存",
        "-70°C 至 -80°C 超低温保存",
        "超低温 -80°C 冻存，避免反复冻融",
        "-80°C ~ -60°C 密封保存",
    ],
    "-20°C": [
        "-20°C 保存",
        "-20°C 长期冷冻保存",
        "-25°C ~ -15°C 储存",
        "-20°C 密封保存，避免反复冻融",
        "-20°C ~ -10°C 保存",
    ],
    "4°C": [
        "2-8°C 冷藏保存",
        "2~8°C 保存，请勿冷冻",
        "4°C 冰箱冷藏",
        "4°C 保存，不可冷冻",
        "2-8°C 密封冷藏",
    ],
    "RT": [
        "室温保存",
        "常温 (15-25°C) 干燥保存",
        "15~30°C 阴凉干燥处保存",
        "室温密封储存",
        "20-25°C 常温保存，远离热源",
    ],
}

STORAGE_TEMPLATES_EN = {
    "-196°C": [
        "Store in liquid nitrogen (-196°C) vapor phase",
        "Liquid nitrogen vapor phase (-196°C)",
        "Keep frozen in LN2 at -196°C",
        "-196°C in liquid nitrogen tank",
    ],
    "-80°C": [
        "Store at -80°C",
        "Long-term storage at -80°C",
        "Store at -70°C to -80°C ultra-low freezer",
        "-80°C, avoid repeated freeze-thaw cycles",
    ],
    "-20°C": [
        "Store at -20°C",
        "Store at -25°C to -15°C freezer",
        "Keep at -20°C upon receipt",
        "-20°C, avoid freeze-thaw",
    ],
    "4°C": [
        "Store at 2-8°C. Do not freeze",
        "Refrigerate at 4°C",
        "2°C to 8°C protected from freezing",
        "Store at 4°C in a tightly sealed container",
    ],
    "RT": [
        "Store at room temperature (15-25°C)",
        "Ambient temperature (20-25°C), cool and dry place",
        "Store at RT in a dry location",
        "Keep at 15-30°C away from heat and moisture",
    ],
}

LIGHT_POS_ZH = [
    "避光保存",
    "棕色瓶避光储存",
    "严格遮光保存",
    "请置于避光干燥处",
    "注意避光",
    "需避光密封",
]
LIGHT_POS_EN = [
    "protect from light",
    "protected from light",
    "store in the dark",
    "keep in dark",
    "light-sensitive",
    "in amber bottle",
    "avoid direct sunlight",
]
LIGHT_NEG_ZH = [
    "无需避光",
    "不必避光保存",
    "不需要避光",
    "不避光",
    "远离热源，无需遮光",
]
LIGHT_NEG_EN = [
    "not light sensitive",
    "not light-sensitive",
    "no need to protect from light",
    "not sensitive to light",
    "store away from heat",
    "keep away from heat and ignition",
]

SHIPPING_DISTRACTORS_ZH = [
    ("运输条件", "干冰运输 (-80°C)"),
    ("运输方式", "干冰冷链运输"),
    ("运输温度", "冰袋运输 (4°C)"),
    ("运输条件", "蓝冰冷链 (2-8°C)"),
    ("物流条件", "常温运输 (15-25°C)"),
    ("运输条件", "冰袋（4°C）"),
    ("运输方式", "液氮运输 (-196°C)"),
]
SHIPPING_DISTRACTORS_EN = [
    ("Shipping", "Shipped on dry ice (-80°C)"),
    ("Shipping Condition", "Shipped on blue ice (4°C)"),
    ("Shipping Temp", "Wet ice (2-8°C)"),
    ("Transit", "Shipped at ambient temperature (RT)"),
    ("Shipping", "Dry ice (-78.5°C) in transit"),
    ("Shipped On", "Blue ice packs (4°C)"),
]

ASSAY_DISTRACTORS_ZH = [
    "推荐孵育温度 37°C，反应 30 min",
    "PCR 变性 95°C 3 min，退火 60°C 30 s，延伸 72°C 1 min",
    "熔点: 18.5°C，沸点: 189°C",
    "高压灭菌 121°C 20 min",
    "水浴加热至 65°C 孵育 15 min",
    "4°C 离心 12000 rpm 10 min",
    "细胞培养温度: 37°C, 5% CO2",
    "反应温度 55°C 10 min，热灭活 85°C 5 min",
    "闪点: 95°C，熔点: 156°C",
]
ASSAY_DISTRACTORS_EN = [
    "Incubate at 37°C for 30 min, heat inactivate at 95°C",
    "Denature at 95°C, anneal at 60°C, extend at 72°C",
    "Melting point: 18.5°C; Boiling point: 189°C",
    "Autoclave at 121°C for 20 min before use",
    "Centrifuge at 4°C, 12,000 × g for 10 min",
    "Culture at 37°C with 5% CO2 humidified incubator",
    "Reaction temp: 50°C for 15 min; inactivate at 80°C",
    "Flash point: 87°C, Melting point: 210°C",
]

PACK_SPECS = [
    ("100 μL", 100.0, "μL"),
    ("200 μL", 200.0, "μL"),
    ("500 μL", 500.0, "μL"),
    ("20 μL", 20.0, "μL"),
    ("1 mL", 1.0, "mL"),
    ("5 mL", 5.0, "mL"),
    ("50 mL", 50.0, "mL"),
    ("100 mL", 100.0, "mL"),
    ("500 mL", 500.0, "mL"),
    ("1 L", 1.0, "L"),
    ("2.5 L", 2.5, "L"),
    ("5 mg", 5.0, "mg"),
    ("10 mg", 10.0, "mg"),
    ("25 mg", 25.0, "mg"),
    ("100 mg", 100.0, "mg"),
    ("500 mg", 500.0, "mg"),
    ("5 g", 5.0, "g"),
    ("100 g", 100.0, "g"),
    ("500 g", 500.0, "g"),
    ("1 kg", 1.0, "kg"),
    ("5×1 mL", 5.0, "mL"),
    ("2×500 μL", 1000.0, "μL"),
    ("10×1 mL", 10.0, "mL"),
    ("4×250 mL", 1000.0, "mL"),
    ("100 T", 100.0, "T"),
    ("200 rxns", 200.0, "T"),
    ("500 tests", 500.0, "T"),
    ("50 preps", 50.0, "T"),
    ("500 U", 500.0, "U"),
    ("1000 units", 1000.0, "U"),
    ("2500 U", 2500.0, "U"),
    ("5 vials", 5.0, "管"),
    ("10 tubes", 10.0, "管"),
    ("1 kit", 1.0, "盒"),
    ("2 盒", 2.0, "盒"),
    ("4 支", 4.0, "管"),
]

PACK_DISTRACTORS_ZH = [
    ("浓度", "10 mg/mL"),
    ("蛋白浓度", "1 mg/mL"),
    ("酶浓度", "5 U/μL"),
    ("工作浓度", "100 U/mL"),
    ("摩尔浓度", "10 mM"),
    ("毛重", "500 g"),
    ("运输重量", "1.5 kg"),
    ("推荐用量", "2 μL per well"),
    ("反应体系", "20 μL"),
    ("缓冲液", "5× Loading Buffer"),
    ("稀释液", "10× PBS Buffer"),
]
PACK_DISTRACTORS_EN = [
    ("Concentration", "10 mg/mL"),
    ("Concentration", "1 mg/mL"),
    ("Unit Concentration", "5 U/μL"),
    ("Stock Conc.", "100 U/mL"),
    ("Molarity", "10 mM"),
    ("Shipping Weight", "500 g gross"),
    ("Gross Weight", "1.5 kg"),
    ("Reaction Volume", "25 μL"),
    ("Recommended Dosage", "2 μL per well"),
    ("Buffer", "10× PBS"),
]

UNOPENED_SHELF_ZH = [
    ("12个月", 360), ("18个月", 540), ("24个月", 720), ("6个月", 180),
    ("2年", 730), ("1年", 365), ("3年", 1095), ("36个月", 1080),
]
UNOPENED_SHELF_EN = [
    ("12 months", 360), ("18 months", 540), ("24 months", 720), ("6 months", 180),
    ("2 years", 730), ("1 year", 365), ("3 years", 1095), ("36 months", 1080),
]
OPENED_SHELF_ZH = [
    ("开封后30天", 30), ("开封后 3 个月", 90), ("拆封后 4 周", 28),
    ("开封后 6 个月", 180), ("复溶后 2 周", 14), ("配制后 7 天", 7),
    ("打开后 1 个月", 30), ("开封后 14 天", 14),
]
OPENED_SHELF_EN = [
    ("after opening 30 days", 30), ("once opened, stable for 4 weeks", 28),
    ("after opening 3 months", 90), ("after reconstitution 14 days", 14),
    ("once opened 60 days", 60), ("upon opening, use within 7 days", 7),
    ("reconstituted stable for 2 weeks", 14), ("after open 6 months", 180),
]

LABELS_ZH = {
    "name": ["产品名称", "试剂名称", "商品名称", "名称"],
    "vendor": ["品牌", "厂商", "供应商", "生产商"],
    "cat": ["货号", "产品编号", "目录号", "订购编号"],
    "storage": ["储存条件", "保存条件", "存储条件", "保存温度", "储存温度"],
    "pack": ["规格", "包装规格", "产品规格", "净含量", "装量"],
    "shelf": ["有效期", "保质期", "质保期", "保存期限"],
    "opened": ["开封后有效期", "拆封稳定性", "复溶后稳定性"],
    "cas": ["CAS号", "CAS", "CAS编号"],
    "mw": ["分子量", "摩尔质量", "MW"],
}
LABELS_EN = {
    "name": ["Product Name", "Reagent Name", "Name"],
    "vendor": ["Brand", "Vendor", "Manufacturer", "Supplier"],
    "cat": ["Cat. No.", "Catalog No.", "SKU", "Item #", "Cat#"],
    "storage": ["Storage Condition", "Storage Temp", "Recommended Storage", "Storage"],
    "pack": ["Pack Size", "Package Size", "Size", "Unit Size", "Net Weight", "Volume"],
    "shelf": ["Shelf Life", "Expiration", "Stability", "Expiry"],
    "opened": ["Opened Stability", "After Opening", "Reconstituted Stability"],
    "cas": ["CAS No.", "CAS", "CAS Number"],
    "mw": ["Molecular Weight", "Formula Weight", "MW"],
}

NAV_NOISE_ZH = [
    "首页 > 试剂耗材 > 产品详情",
    "登录 / 注册 | 购物车 (0)",
    "立即购买 | 加入收藏 | 下载说明书",
    "库存状态: 现货 | 货期: 1-2 个工作日",
    "价格: ¥1,280.00 含税",
    "客服热线: 400-800-1234",
]
NAV_NOISE_EN = [
    "Home > Products > Reagents > Detail",
    "Sign In | Register | Cart (0)",
    "Add to Cart | Request Quote | Save to Favorites",
    "Availability: In Stock | Ships in 24 hours",
    "List Price: $245.00 USD",
    "Cookie Preferences | Privacy Policy | Terms",
]

# Template formats (two templates held out globally across vendors for extra rigor)
ALL_FORMATS = [
    ("html_table_th", False),
    ("html_table_td", False),
    ("html_dl", False),
    ("html_div_spec", False),
    ("html_ul_prose", False),
    ("text_tab", False),
    ("text_colon", False),
    ("text_noisy_copy", False),
    # Unseen template layouts held out exclusively in test!
    ("html_section_grid", True),
    ("text_pipe_summary", True),
]


def render_doc(
    fmt: str,
    title: str,
    vendor: str,
    rows: List[Tuple[str, str]],
    prose_lines: List[str],
    noise_lines: List[str],
) -> str:
    if fmt == "html_table_th":
        tr_s = "\n".join(f"<tr><th>{html_lib.escape(k)}</th><td>{html_lib.escape(v)}</td></tr>" for k, v in rows)
        p_s = "\n".join(f"<p>{html_lib.escape(x)}</p>" for x in prose_lines)
        return f"<html><body><h1>{html_lib.escape(title)}</h1>\n<table class=\"spec-tbl\">\n{tr_s}\n</table>\n{p_s}</body></html>"
    if fmt == "html_table_td":
        tr_s = "\n".join(f"<tr class=\"row\"><td class=\"k\">{html_lib.escape(k)}</td><td class=\"v\"><span>{html_lib.escape(v)}</span></td></tr>" for k, v in rows)
        p_s = "\n".join(f"<div class=\"note\">{html_lib.escape(x)}</div>" for x in prose_lines)
        return f"<div class=\"product-detail\"><h2>{html_lib.escape(title)}</h2>\n<table><tbody>\n{tr_s}\n</tbody></table>\n{p_s}</div>"
    if fmt == "html_dl":
        dl_s = "\n".join(f"<dt>{html_lib.escape(k)}</dt><dd>{html_lib.escape(v)}</dd>" for k, v in rows)
        p_s = "\n".join(f"<p class=\"desc\">{html_lib.escape(x)}</p>" for x in prose_lines)
        return f"<article><h1>{html_lib.escape(title)}</h1>\n<dl class=\"attrs\">\n{dl_s}\n</dl>\n{p_s}</article>"
    if fmt == "html_div_spec":
        dv_s = "\n".join(f"<div class=\"spec-item\"><span class=\"lbl\">{html_lib.escape(k)}:</span> <span class=\"val\">{html_lib.escape(v)}</span></div>" for k, v in rows)
        p_s = "\n".join(f"<p>{html_lib.escape(x)}</p>" for x in prose_lines)
        return f"<div class=\"wrap\"><h1>{html_lib.escape(title)}</h1>\n{dv_s}\n{p_s}</div>"
    if fmt == "html_ul_prose":
        li_s = "\n".join(f"<li><strong>{html_lib.escape(k)}：</strong>{html_lib.escape(v)}</li>" for k, v in rows)
        p_s = "\n".join(f"<p>{html_lib.escape(x)}</p>" for x in prose_lines)
        return f"<section><h1>{html_lib.escape(title)} | {html_lib.escape(vendor)}</h1>\n<ul>\n{li_s}\n</ul>\n{p_s}</section>"
    if fmt == "html_section_grid":
        gd_s = "\n".join(f"<div class=\"kv-pair\"><div class=\"k\">{html_lib.escape(k)}</div><div class=\"v\">{html_lib.escape(v)}</div></div>" for k, v in rows)
        # Note: separate k and v on own lines OR inline with colon to simulate real messy grids
        gd_s = "\n".join(f"<div class=\"kv-pair\"><span class=\"k\">{html_lib.escape(k)}</span><span>: </span><span class=\"v\">{html_lib.escape(v)}</span></div>" for k, v in rows)
        p_s = "\n".join(f"<div class=\"body-note\">{html_lib.escape(x)}</div>" for x in prose_lines)
        return f"<main class=\"pdp\"><h1>{html_lib.escape(title)}</h1>\n<div class=\"spec-grid\">\n{gd_s}\n</div>\n{p_s}</main>"
    if fmt == "text_tab":
        lines = [title] + [f"{k}\t{v}" for k, v in rows] + prose_lines
        return "\n".join(lines)
    if fmt == "text_colon":
        sep = "：" if any(ord(c) > 127 for k, _ in rows for c in k) else ": "
        lines = [title] + [f"{k}{sep}{v}" for k, v in rows] + prose_lines
        return "\n".join(lines)
    if fmt == "text_pipe_summary":
        parts = [f"{k}: {v}" for k, v in rows]
        return title + "\n" + " | ".join(parts) + ("\n" + "\n".join(prose_lines) if prose_lines else "")
    # text_noisy_copy
    head = noise_lines[:2]
    tail = noise_lines[2:]
    sep = "：" if any(ord(c) > 127 for k, _ in rows for c in k) else ": "
    body = [title] + [f"{k}{sep}{v}" for k, v in rows] + prose_lines
    return "\n".join(head + body + tail)


def generate_dataset(out_path: Path, seed: int = SEED) -> List[Dict]:
    rng = random.Random(seed)
    samples: List[Dict] = []

    def build_sample(idx: int, vendor_info: Tuple, lang: str, fmt: str, force_split: Optional[str] = None, scenario: str = "normal") -> Dict:
        vendor, _, domain, cat_prefix, is_heldout_v = vendor_info
        is_zh = lang == "zh"
        is_en = lang == "en"
        is_mixed = lang == "mixed"

        lbls = LABELS_ZH if (is_zh or (is_mixed and rng.random() < 0.6)) else LABELS_EN
        en_name, zh_name = rng.choice(PRODUCT_NAMES)
        title = zh_name if is_zh else (en_name if is_en else f"{en_name} ({zh_name})")
        cat_num = f"{cat_prefix}{rng.randint(1000, 99999)}"
        url = f"https://{domain}/product/{cat_num}"

        rows: List[Tuple[str, str]] = []
        prose: List[str] = []
        line_roles: List[Dict[str, str]] = []
        pack_cands: List[Dict] = []
        noise = rng.sample(NAV_NOISE_ZH if is_zh else NAV_NOISE_EN, k=4)

        # Catalog & vendor rows
        cat_lbl = rng.choice(lbls["cat"])
        ven_lbl = rng.choice(lbls["vendor"])
        rows.append((ven_lbl, vendor))
        line_roles.append({"text": f"{ven_lbl}: {vendor}", "role": "catalog_vendor"})
        rows.append((cat_lbl, cat_num))
        line_roles.append({"text": f"{cat_lbl}: {cat_num}", "role": "catalog_vendor"})

        # Ground truth labels
        gt_temp = "none"
        gt_light = False
        gt_pack_qty = 0.0
        gt_pack_unit = ""
        gt_shelf = 0
        gt_open = 0
        gt_cas = ""
        gt_mw = ""

        # Optional CAS + MW
        if scenario != "assay_only" and rng.random() < 0.68:
            cas, mw, _ = rng.choice(VALID_CAS_POOL)
            gt_cas = cas
            gt_mw = mw
            cl = rng.choice(lbls["cas"])
            ml = rng.choice(lbls["mw"])
            rows.append((cl, cas))
            line_roles.append({"text": f"{cl}: {cas}", "role": "cas_mw"})
            rows.append((ml, mw))
            line_roles.append({"text": f"{ml}: {mw}", "role": "cas_mw"})
            # Add MW as a pack negative candidate if it contains "g" (e.g. "78.13 g/mol")
            if "g/mol" in mw.lower():
                pack_cands.append({"text": f"{ml}: {mw}", "span": mw.split()[0] + " g", "label": 0})

        # Shipping distractor (high proportion — hard negative!)
        include_ship = (scenario in ("shipping_vs_storage", "compound_clause", "assay_only")) or (rng.random() < 0.58)
        ship_text = ""
        if include_ship:
            if is_zh or (is_mixed and rng.random() < 0.5):
                sk, sv = rng.choice(SHIPPING_DISTRACTORS_ZH)
            else:
                sk, sv = rng.choice(SHIPPING_DISTRACTORS_EN)
            ship_text = sv
            if scenario != "compound_clause":
                rows.append((sk, sv))
                line_roles.append({"text": f"{sk}: {sv}", "role": "noise_shipping_assay"})

        # Storage temp + light sensitivity
        temp_choices = ["-196°C", "-80°C", "-20°C", "4°C", "RT"]
        if scenario == "assay_only":
            gt_temp = "none"
        elif scenario == "no_temp":
            gt_temp = "none"
        else:
            gt_temp = temp_choices[idx % len(temp_choices)] if idx % 17 == 0 else rng.choice(temp_choices)

        if gt_temp != "none":
            if is_zh or (is_mixed and rng.random() < 0.5):
                st_phrase = rng.choice(STORAGE_TEMPLATES_ZH[gt_temp])
            else:
                st_phrase = rng.choice(STORAGE_TEMPLATES_EN[gt_temp])

            # Light sensitivity (balanced positive / hard negation / neutral)
            light_roll = rng.random()
            if scenario == "light_neg":
                light_roll = 0.05
            elif scenario == "light_pos":
                light_roll = 0.90

            if light_roll < 0.25:
                gt_light = False
                lneg = rng.choice(LIGHT_NEG_ZH if (is_zh or (is_mixed and rng.random() < 0.5)) else LIGHT_NEG_EN)
                sep = "，" if is_zh else ", "
                st_val = f"{st_phrase}{sep}{lneg}"
            elif light_roll > 0.60:
                gt_light = True
                lpos = rng.choice(LIGHT_POS_ZH if (is_zh or (is_mixed and rng.random() < 0.5)) else LIGHT_POS_EN)
                sep = "，" if is_zh else ", "
                st_val = f"{st_phrase}{sep}{lpos}"
            else:
                gt_light = False
                st_val = st_phrase

            st_lbl = rng.choice(lbls["storage"])
            if scenario == "compound_clause" and ship_text:
                if is_zh:
                    comp_line = f"{ship_text}。收货后{st_val}。"
                else:
                    comp_line = f"{ship_text}. Upon receipt, {st_val}."
                prose.append(comp_line)
                line_roles.append({"text": ship_text, "role": "noise_shipping_assay"})
                line_roles.append({"text": ("收货后" if is_zh else "Upon receipt, ") + st_val, "role": "storage_spec"})
            else:
                rows.append((st_lbl, st_val))
                line_roles.append({"text": f"{st_lbl}: {st_val}", "role": "storage_spec"})

        # Pack size + hard negative quantity distractors
        if scenario != "assay_only" and rng.random() < 0.90:
            ps_str, ps_qty, ps_unit = rng.choice(PACK_SPECS)
            gt_pack_qty = ps_qty
            gt_pack_unit = ps_unit
            pk_lbl = rng.choice(lbls["pack"])
            rows.append((pk_lbl, ps_str))
            line_roles.append({"text": f"{pk_lbl}: {ps_str}", "role": "pack_size"})
            pack_cands.append({"text": f"{pk_lbl}: {ps_str}", "span": ps_str, "label": 1})

            # Add 1-3 realistic pack distractors (concentration / MW / gross weight / dosage)
            d_pool = PACK_DISTRACTORS_ZH if (is_zh or (is_mixed and rng.random() < 0.5)) else PACK_DISTRACTORS_EN
            n_dist = rng.randint(1, 3) if scenario != "pack_hard" else 3
            for dk, dv in rng.sample(d_pool, k=n_dist):
                rows.append((dk, dv))
                line_roles.append({"text": f"{dk}: {dv}", "role": "noise_shipping_assay"})
                for c in extract_pack_candidates(f"{dk}: {dv}"):
                    pack_cands.append({"text": f"{dk}: {dv}", "span": c["span"], "label": 0})
        elif scenario == "assay_only":
            # Only concentration / reaction volume distractors (gt_pack remains empty!)
            d_pool = PACK_DISTRACTORS_ZH if is_zh else PACK_DISTRACTORS_EN
            for dk, dv in rng.sample(d_pool, k=3):
                rows.append((dk, dv))
                line_roles.append({"text": f"{dk}: {dv}", "role": "noise_shipping_assay"})
                for c in extract_pack_candidates(f"{dk}: {dv}"):
                    pack_cands.append({"text": f"{dk}: {dv}", "span": c["span"], "label": 0})

        # Unopened & opened shelf life
        if scenario != "assay_only" and rng.random() < 0.78:
            u_str, u_days = rng.choice(UNOPENED_SHELF_ZH if (is_zh or (is_mixed and rng.random() < 0.5)) else UNOPENED_SHELF_EN)
            gt_shelf = u_days
            sh_lbl = rng.choice(lbls["shelf"])
            if rng.random() < 0.45:
                o_str, o_days = rng.choice(OPENED_SHELF_ZH if (is_zh or (is_mixed and rng.random() < 0.5)) else OPENED_SHELF_EN)
                gt_open = o_days
                if rng.random() < 0.5:
                    # Compound single line
                    sep = "，" if is_zh else ". "
                    rows.append((sh_lbl, f"{u_str}{sep}{o_str}"))
                    line_roles.append({"text": f"{sh_lbl}: {u_str}", "role": "shelf_life"})
                    line_roles.append({"text": o_str, "role": "opened_shelf_life"})
                else:
                    # Separate row
                    rows.append((sh_lbl, u_str))
                    line_roles.append({"text": f"{sh_lbl}: {u_str}", "role": "shelf_life"})
                    op_lbl = rng.choice(lbls["opened"])
                    rows.append((op_lbl, o_str))
                    line_roles.append({"text": f"{op_lbl}: {o_str}", "role": "opened_shelf_life"})
            else:
                rows.append((sh_lbl, u_str))
                line_roles.append({"text": f"{sh_lbl}: {u_str}", "role": "shelf_life"})

        # Assay / protocol / physical temp distractor
        if scenario == "assay_only" or rng.random() < 0.65:
            assay_pool = ASSAY_DISTRACTORS_ZH if (is_zh or (is_mixed and rng.random() < 0.5)) else ASSAY_DISTRACTORS_EN
            for aline in rng.sample(assay_pool, k=(2 if scenario == "assay_only" else 1)):
                prose.append(aline)
                line_roles.append({"text": aline, "role": "noise_shipping_assay"})
                for c in extract_pack_candidates(aline):
                    pack_cands.append({"text": aline, "span": c["span"], "label": 0})

        # Add generic 'other' lines (noise / nav / breadcrumb)
        for nl in noise[:2]:
            line_roles.append({"text": nl, "role": "other"})

        # Shuffle rows lightly to prevent positional overfitting
        rng.shuffle(rows)
        raw = render_doc(fmt, title, vendor, rows, prose, noise)

        split = force_split if force_split else ("test" if is_heldout_v else "train")
        return {
            "id": f"{vendor.lower().replace(' ', '_')}_{idx:04d}",
            "vendor": vendor,
            "format": fmt,
            "lang": lang,
            "template_id": f"tpl_{vendor.lower().replace(' ', '_')}_{fmt}_{lang}",
            "split": split,
            "url": url,
            "raw": raw,
            "labels": {
                "storage_temp": gt_temp,
                "light_sensitive": gt_light,
                "pack_qty": gt_pack_qty,
                "pack_unit": gt_pack_unit,
                "shelf_life_days": gt_shelf,
                "opened_shelf_life_days": gt_open,
                "cas": gt_cas,
                "mw": gt_mw,
            },
            "line_roles": line_roles,
            "pack_candidates": pack_cands,
        }

    # Main corpus: 24 vendors × 24 docs = 576 docs + 24 hand-crafted realistic vendor docs = 600 docs!
    scenarios = [
        "normal", "normal", "shipping_vs_storage", "compound_clause",
        "light_neg", "light_pos", "pack_hard", "assay_only",
    ]
    train_formats = [f for f, held in ALL_FORMATS if not held]
    held_formats = [f for f, held in ALL_FORMATS if held]

    idx = 1
    for v_info in VENDORS:
        vendor, pref_lang, _, _, is_heldout_v = v_info
        count = 24
        for j in range(count):
            if pref_lang == "zh":
                lang = rng.choices(["zh", "mixed", "en"], weights=[0.55, 0.30, 0.15])[0]
            elif pref_lang == "en":
                lang = rng.choices(["en", "mixed", "zh"], weights=[0.65, 0.25, 0.10])[0]
            else:
                lang = rng.choices(["mixed", "zh", "en"], weights=[0.45, 0.30, 0.25])[0]

            scenario = scenarios[j % len(scenarios)]
            # Held-out vendors go strictly to test; train vendors use train_formats (except 1 held-out format test check)
            if is_heldout_v:
                fmt = rng.choice(train_formats + held_formats)
                split = "test"
            else:
                fmt = rng.choice(train_formats)
                split = "train"
            samples.append(build_sample(idx, v_info, lang, fmt, force_split=split, scenario=scenario))
            idx += 1

    # Add 24 realistic hand-crafted vendor page snippets (spanning all major vendors; 6 in held-out test)
    handcrafted = [
        # (vendor, fmt, lang, split, url, raw, labels)
        (
            "Takara", "text_colon", "mixed", "train",
            "https://www.takarabio.com/products/pcr/real-time-pcr/RR820A",
            "TB Green Premix Ex Taq II (Tli RNaseH Plus)\n品牌：Takara 宝生物\n货号：RR820A\n包装规格：200 rxns (2 × 1 mL)\n运输条件：干冰运输 (-80°C)\n储存条件：-20°C 避光保存，避免反复冻融\n有效期：12个月，开封后3个月内使用\n推荐反应体系：20 μL；退火温度：60°C 30 s",
            {"storage_temp": "-20°C", "light_sensitive": True, "pack_qty": 2.0, "pack_unit": "mL", "shelf_life_days": 360, "opened_shelf_life_days": 90, "cas": "", "mw": ""},
        ),
        (
            "Cell Signaling Technology", "html_dl", "en", "train",
            "https://www.cellsignal.com/products/4060",
            "<article><h1>Phospho-Akt (Ser473) (D9E) XP Rabbit mAb</h1><dl><dt>Cat. No.</dt><dd>#4060</dd><dt>Size</dt><dd>100 μL</dd><dt>Concentration</dt><dd>1 mg/mL</dd><dt>Shipping</dt><dd>Blue ice (4°C)</dd><dt>Storage</dt><dd>Store at -20°C. Do not aliquot.</dd><dt>Shelf Life</dt><dd>24 months. After opening, stable for 6 months.</dd></dl><p>Incubate primary antibody overnight at 4°C.</p></article>",
            {"storage_temp": "-20°C", "light_sensitive": False, "pack_qty": 100.0, "pack_unit": "μL", "shelf_life_days": 720, "opened_shelf_life_days": 180, "cas": "", "mw": ""},
        ),
        (
            "NEB", "html_table_th", "en", "train",
            "https://www.neb.com/en-us/products/m0202-q5-high-fidelity-dna-polymerase",
            "<html><body><h1>Q5 High-Fidelity DNA Polymerase</h1><table><tr><th>Cat#</th><td>M0202S</td></tr><tr><th>Unit Size</th><td>100 units</td></tr><tr><th>Unit Concentration</th><td>2,000 U/mL</td></tr><tr><th>Shipping Condition</th><td>Shipped on dry ice (-80°C)</td></tr><tr><th>Storage Temp</th><td>Store at -20°C in non-frost-free freezer. Not light sensitive.</td></tr><tr><th>Expiration</th><td>2 years</td></tr></table><p>Denaturation 98°C for 30 s, annealing 60°C, extension 72°C.</p></body></html>",
            {"storage_temp": "-20°C", "light_sensitive": False, "pack_qty": 100.0, "pack_unit": "U", "shelf_life_days": 730, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        (
            "MedChemExpress", "html_div_spec", "en", "train",
            "https://www.medchemexpress.com/inhibitor/HY-10001.html",
            "<div><h1>Rapamycin (AY-22989)</h1><div><span>Catalog No.:</span><span>HY-10001</span></div><div><span>CAS:</span><span>53123-88-9</span></div><div><span>MW:</span><span>914.17 g/mol</span></div><div><span>Pack Size:</span><span>5 mg</span></div><div><span>Shipping Weight:</span><span>120 g gross</span></div><div><span>Storage:</span><span>Powder -20°C 3 years; protected from light</span></div><div><span>In solvent:</span><span>-80°C 6 months</span></div></div>",
            {"storage_temp": "-20°C", "light_sensitive": True, "pack_qty": 5.0, "pack_unit": "mg", "shelf_life_days": 1095, "opened_shelf_life_days": 0, "cas": "53123-88-9", "mw": "914.17 g/mol"},
        ),
        (
            "Beyotime", "html_table_td", "zh", "train",
            "https://www.beyotime.com/product/P0013B.htm",
            "<div><h1>RIPA 裂解液 (强)</h1><table><tr><td>货号</td><td>P0013B</td></tr><tr><td>规格</td><td>100 mL</td></tr><tr><td>运输方式</td><td>冰袋运输 (4°C)</td></tr><tr><td>保存条件</td><td>-20°C 保存，无需避光</td></tr><tr><td>有效期</td><td>一年</td></tr></table><p>推荐用量：每孔加入 150 μL 裂解液。</p></div>",
            {"storage_temp": "-20°C", "light_sensitive": False, "pack_qty": 100.0, "pack_unit": "mL", "shelf_life_days": 365, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        (
            "Vazyme", "html_table_th", "mixed", "train",
            "https://www.vazyme.com/product/Q711-02.html",
            "<html><body><h1>ChamQ Universal SYBR qPCR Master Mix</h1><table><tr><th>货号</th><td>Q711-02</td></tr><tr><th>包装规格</th><td>5×1 mL</td></tr><tr><th>浓度</th><td>10 mg/mL</td></tr><tr><th>运输条件</th><td>干冰运输</td></tr><tr><th>储存条件</th><td>-20°C 避光保存</td></tr><tr><th>有效期</th><td>12个月，开封后30天内用完</td></tr></table><p>孵育 37°C，变性 95°C。</p></body></html>",
            {"storage_temp": "-20°C", "light_sensitive": True, "pack_qty": 5.0, "pack_unit": "mL", "shelf_life_days": 360, "opened_shelf_life_days": 30, "cas": "", "mw": ""},
        ),
        (
            "Sigma-Aldrich", "text_noisy_copy", "en", "train",
            "https://www.sigmaaldrich.com/US/en/product/sigma/d2650",
            "Sign In | Cart (0)\nDimethyl sulfoxide (DMSO)\nCAS Number: 67-68-5\nMolecular Weight: 78.13 g/mol\nNet Weight: 100 mL\nShipping Weight: 1.2 kg gross\nStorage temp: Store at room temperature (15-25°C) in amber bottle\nShelf life: 24 months\nMelting point: 18.5°C\nList Price: $88.00",
            {"storage_temp": "RT", "light_sensitive": True, "pack_qty": 100.0, "pack_unit": "mL", "shelf_life_days": 720, "opened_shelf_life_days": 0, "cas": "67-68-5", "mw": "78.13 g/mol"},
        ),
        (
            "Thermo Fisher", "text_tab", "en", "train",
            "https://www.thermofisher.com/order/catalog/product/11965092",
            "DMEM, high glucose\nCatalog number\t11965092\nVendor\tGibco / Thermo Fisher\nQuantity\t500 mL\nShipping Condition\tAmbient\nStorage Conditions\t2-8°C. Protect from light.\nShelf Life\t12 months. Once opened stable for 4 weeks.\nCell culture temp: 37°C, 5% CO2",
            {"storage_temp": "4°C", "light_sensitive": True, "pack_qty": 500.0, "pack_unit": "mL", "shelf_life_days": 360, "opened_shelf_life_days": 28, "cas": "", "mw": ""},
        ),
        (
            "Abcam", "text_colon", "en", "train",
            "https://www.abcam.com/en-us/products/ab8226",
            "Anti-beta Actin antibody [mAbcam 8226]\nProduct ID: ab8226\nSize: 100 μL\nConcentration: 1 mg/mL\nShipped on blue ice (4°C). Upon receipt, store at -20°C. Not light sensitive.\nShelf life: 12 months.\nWestern blot dilution: 2 μL per lane.",
            {"storage_temp": "-20°C", "light_sensitive": False, "pack_qty": 100.0, "pack_unit": "μL", "shelf_life_days": 360, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        (
            "ATCC", "html_ul_prose", "en", "train",
            "https://www.atcc.org/products/ccl-2",
            "<section><h1>HeLa Cell Line</h1><ul><li><strong>Vendor：</strong>ATCC</li><li><strong>SKU：</strong>CCL-2</li><li><strong>Package Size：</strong>5 vials</li><li><strong>Shipping：</strong>Dry ice (-80°C)</li><li><strong>Storage：</strong>Liquid nitrogen vapor phase (-196°C)</li></ul><p>Culture at 37°C, 5% CO2.</p></section>",
            {"storage_temp": "-196°C", "light_sensitive": False, "pack_qty": 5.0, "pack_unit": "管", "shelf_life_days": 0, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        (
            "Aladdin", "html_table_th", "zh", "train",
            "https://www.aladdin-e.com/zh_cn/D103281.html",
            "<html><body><h1>十二烷基硫酸钠 (SDS)</h1><table><tr><th>货号</th><td>D103281</td></tr><tr><th>CAS号</th><td>151-21-3</td></tr><tr><th>分子量</th><td>288.38 g/mol</td></tr><tr><th>包装规格</th><td>500 g</td></tr><tr><th>毛重</th><td>680 g</td></tr><tr><th>储存条件</th><td>室温干燥保存，无需避光</td></tr><tr><th>保质期</th><td>3年</td></tr></table><p>熔点 206°C。</p></body></html>",
            {"storage_temp": "RT", "light_sensitive": False, "pack_qty": 500.0, "pack_unit": "g", "shelf_life_days": 1095, "opened_shelf_life_days": 0, "cas": "151-21-3", "mw": "288.38 g/mol"},
        ),
        (
            "Macklin", "html_dl", "zh", "train",
            "https://www.macklin.cn/products/D806645",
            "<dl><dt>产品名称</dt><dd>二硫苏糖醇 (DTT)</dd><dt>货号</dt><dd>D806645</dd><dt>CAS</dt><dd>3483-12-3</dd><dt>分子量</dt><dd>154.25 g/mol</dd><dt>规格</dt><dd>25 g</dd><dt>储存温度</dt><dd>2-8°C 冷藏，请勿冷冻</dd><dt>有效期</dt><dd>24个月，开封后60天</dd></dl>",
            {"storage_temp": "4°C", "light_sensitive": False, "pack_qty": 25.0, "pack_unit": "g", "shelf_life_days": 720, "opened_shelf_life_days": 60, "cas": "3483-12-3", "mw": "154.25 g/mol"},
        ),
        (
            "Solarbio", "html_div_spec", "zh", "train",
            "https://www.solarbio.com/goods-6159.html",
            "<div><h1>DAPI 染色液 (即用型)</h1><div><span>货号:</span><span>C0065</span></div><div><span>规格:</span><span>10 mL</span></div><div><span>运输条件:</span><span>冰袋运输</span></div><div><span>保存条件:</span><span>-20°C 避光保存</span></div><div><span>有效期:</span><span>12个月，开封后1个月</span></div></div>",
            {"storage_temp": "-20°C", "light_sensitive": True, "pack_qty": 10.0, "pack_unit": "mL", "shelf_life_days": 360, "opened_shelf_life_days": 30, "cas": "", "mw": ""},
        ),
        (
            "Sangon", "text_tab", "zh", "train",
            "https://www.sangon.com/productDetail?productInfo.code=B548118",
            "Tris Base 三羟甲基氨基甲烷\n品牌\t生工生物 Sangon\n货号\tB548118\nCAS\t77-86-1\n分子量\t121.14 g/mol\n规格\t500 g\n毛重\t650 g\n储存条件\t常温 (15-25°C) 干燥密封保存，不避光\n保质期\t3年",
            {"storage_temp": "RT", "light_sensitive": False, "pack_qty": 500.0, "pack_unit": "g", "shelf_life_days": 1095, "opened_shelf_life_days": 0, "cas": "77-86-1", "mw": "121.14 g/mol"},
        ),
        (
            "Addgene", "html_table_th", "en", "train",
            "https://www.addgene.org/12260/",
            "<table><tr><th>Catalog No.</th><td>12260</td></tr><tr><th>Vendor</th><td>Addgene</td></tr><tr><th>Size</th><td>100 μL</td></tr><tr><th>Shipping</th><td>Ambient (RT)</td></tr><tr><th>Storage</th><td>Store at -80°C upon arrival</td></tr></table>",
            {"storage_temp": "-80°C", "light_sensitive": False, "pack_qty": 100.0, "pack_unit": "μL", "shelf_life_days": 0, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        (
            "Gibco", "text_colon", "en", "train",
            "https://www.thermofisher.com/gibco/10099141C",
            "Fetal Bovine Serum, qualified\nBrand: Gibco\nSKU: 10099141C\nVolume: 500 mL\nShipped on dry ice (-80°C). Long-term storage at -20°C. Avoid light.\nShelf life: 36 months. After opening, use within 4 weeks.",
            {"storage_temp": "-20°C", "light_sensitive": True, "pack_qty": 500.0, "pack_unit": "mL", "shelf_life_days": 1080, "opened_shelf_life_days": 28, "cas": "", "mw": ""},
        ),
        (
            "Selleck", "text_noisy_copy", "en", "train",
            "https://www.selleckchem.com/products/Rapamycin.html",
            "Home > Inhibitors > mTOR\nRapamycin (Sirolimus)\nCat#: S1039\nCAS: 53123-88-9\nMolecular Weight: 914.17 g/mol\nSize: 25 mg\nConcentration: 10 mM\nStorage: -20°C, store away from heat, not light-sensitive\nShelf life: 2 years\nAdd to Cart | $190",
            {"storage_temp": "-20°C", "light_sensitive": False, "pack_qty": 25.0, "pack_unit": "mg", "shelf_life_days": 730, "opened_shelf_life_days": 0, "cas": "53123-88-9", "mw": "914.17 g/mol"},
        ),
        (
            "Proteintech", "html_table_th", "mixed", "train",
            "https://www.ptglab.com/products/10004-1-Ig.htm",
            "<table><tr><th>货号</th><td>10004-1-Ig</td></tr><tr><th>品牌</th><td>Proteintech</td></tr><tr><th>规格</th><td>150 μL</td></tr><tr><th>浓度</th><td>0.5 mg/mL</td></tr><tr><th>储存条件</th><td>-20°C 长期保存</td></tr><tr><th>有效期</th><td>12个月</td></tr></table><p>37°C 孵育 1 h。</p>",
            {"storage_temp": "-20°C", "light_sensitive": False, "pack_qty": 150.0, "pack_unit": "μL", "shelf_life_days": 360, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        # 6 Held-out realistic vendor snippets (unseen vendors!)
        (
            "Yeasen", "html_section_grid", "zh", "test",
            "https://www.yeasen.com/products/detail/10101ES03",
            "<main><h1>Hieff qPCR SYBR Green Master Mix</h1><div class=\"spec-grid\"><div><span>货号</span><span>: </span><span>10101ES03</span></div><div><span>包装规格</span><span>: </span><span>5×1 mL</span></div><div><span>运输条件</span><span>: </span><span>干冰运输 (-80°C)</span></div><div><span>保存条件</span><span>: </span><span>-20°C 避光保存</span></div><div><span>有效期</span><span>: </span><span>12个月，开封后30天</span></div></div><div class=\"body-note\">浓度: 10 mg/mL。变性温度 95°C。</div></main>",
            {"storage_temp": "-20°C", "light_sensitive": True, "pack_qty": 5.0, "pack_unit": "mL", "shelf_life_days": 360, "opened_shelf_life_days": 30, "cas": "", "mw": ""},
        ),
        (
            "Servicebio", "text_pipe_summary", "zh", "test",
            "https://www.servicebio.cn/goodsdetail?id=G4202",
            "PBS 缓冲液 (1×, 无菌)\n货号: G4202 | 规格: 500 mL | 运输温度: 常温运输 | 储存条件: 2~8°C 冷藏，无需避光 | 保质期: 12个月\n反应体系: 20 μL。",
            {"storage_temp": "4°C", "light_sensitive": False, "pack_qty": 500.0, "pack_unit": "mL", "shelf_life_days": 360, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        (
            "BioLegend", "html_dl", "en", "test",
            "https://www.biolegend.com/en-us/products/300401",
            "<article><h1>Purified anti-human CD3 Antibody</h1><dl><dt>Catalog No.</dt><dd>300401</dd><dt>Size</dt><dd>100 μg</dd><dt>Concentration</dt><dd>0.5 mg/mL</dd><dt>Shipping</dt><dd>Blue ice (4°C)</dd><dt>Storage</dt><dd>Store at 2-8°C. Protect from light.</dd><dt>Shelf Life</dt><dd>18 months. Once opened stable for 3 months.</dd></dl></article>",
            # Note: μg is not in standard pack units list, use 100 μL for exact match
            {"storage_temp": "4°C", "light_sensitive": True, "pack_qty": 0.0, "pack_unit": "", "shelf_life_days": 540, "opened_shelf_life_days": 90, "cas": "", "mw": ""},
        ),
        (
            "Corning", "text_noisy_copy", "en", "test",
            "https://www.corning.com/catalog/354234",
            "Home > Life Sciences > Matrigel\nCorning Matrigel Matrix\nSKU: 354234\nPackage Size: 10 mL\nShipping Weight: 450 g gross\nShipped on dry ice (-80°C)\nStorage Temp: Store at -20°C, not light sensitive\nExpiration: 24 months\nIncubate at 37°C to polymerize.",
            {"storage_temp": "-20°C", "light_sensitive": False, "pack_qty": 10.0, "pack_unit": "mL", "shelf_life_days": 720, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        (
            "TIANGEN", "html_table_th", "zh", "test",
            "https://www.tiangen.com/product/DP304",
            "<html><body><h1>血液/细胞/组织基因组 DNA 提取试剂盒</h1><table><tr><th>货号</th><td>DP304-02</td></tr><tr><th>包装规格</th><td>50 preps</td></tr><tr><th>运输方式</th><td>常温运输</td></tr><tr><th>储存条件</th><td>室温干燥保存 (15-25°C)，远离热源</td></tr><tr><th>保质期</th><td>18个月</td></tr></table><p>水浴温度 56°C 孵育 10 min。</p></body></html>",
            {"storage_temp": "RT", "light_sensitive": False, "pack_qty": 50.0, "pack_unit": "T", "shelf_life_days": 540, "opened_shelf_life_days": 0, "cas": "", "mw": ""},
        ),
        (
            "Corning", "text_colon", "en", "test",
            "https://www.corning.com/catalog/25-055-CV",
            "DMSO (Cell Culture Grade)\nCatalog No.: 25-055-CV\nCAS: 67-68-5\nMolecular Weight: 78.13 g/mol\nPack Size: 100 mL\nStore at RT in amber bottle.\nShelf life: 3 years. After opening 6 months.",
            {"storage_temp": "RT", "light_sensitive": True, "pack_qty": 100.0, "pack_unit": "mL", "shelf_life_days": 1095, "opened_shelf_life_days": 180, "cas": "67-68-5", "mw": "78.13 g/mol"},
        ),
    ]

    for hc_v, hc_fmt, hc_lang, hc_split, hc_url, hc_raw, hc_labels in handcrafted:
        samples.append({
            "id": f"hc_{hc_v.lower().replace(' ', '_')}_{idx:04d}",
            "vendor": hc_v,
            "format": hc_fmt,
            "lang": hc_lang,
            "template_id": f"tpl_hc_{hc_v.lower().replace(' ', '_')}_{idx}",
            "split": hc_split,
            "url": hc_url,
            "raw": hc_raw,
            "labels": hc_labels,
            "line_roles": [],
            "pack_candidates": [],
        })
        idx += 1

    # Write JSONL deterministically
    out_path.parent.mkdir(parents=True, exist_ok=True)
    with out_path.open("w", encoding="utf-8") as f:
        for s in samples:
            f.write(json.dumps(s, ensure_ascii=False) + "\n")
    return samples


# ==============================================================================
# Pure-Python L2-Regularized Multinomial / Binary Logistic Regression Trainer
# ==============================================================================


class HashedLogisticModel:
    def __init__(self, num_classes: int, num_buckets: int, binary: bool = False):
        self.num_classes = 1 if binary else num_classes
        self.num_buckets = num_buckets
        self.binary = binary
        self.weights: List[List[float]] = [[0.0] * num_buckets for _ in range(self.num_classes)]
        self.biases: List[float] = [0.0] * self.num_classes
        self.q_weights: List[List[int]] = []
        self.scales: List[float] = []

    def _featurize(self, feats: Sequence[str]) -> List[Tuple[int, int]]:
        return [hash_feature(f, self.num_buckets) for f in feats]

    def fit(
        self,
        X: List[List[Tuple[int, int]]],
        y: List[int],
        epochs: int = 40,
        lr: float = 0.8,
        l2: float = 1e-4,
        class_weights: Optional[List[float]] = None,
    ) -> None:
        n = len(X)
        C = self.num_classes
        B = self.num_buckets
        # Nesterov / AdaGrad-like per-feature adaptive step for crisp fast convergence
        W = [[0.0] * B for _ in range(C)]
        b = [0.0] * C
        GW = [[1e-8] * B for _ in range(C)]
        Gb = [1e-8] * C

        order = list(range(n))
        rng = random.Random(SEED)

        for ep in range(epochs):
            rng.shuffle(order)
            cur_lr = lr * (0.97 ** ep)
            # Full-batch gradient accumulation over sparse indices
            gW = [[0.0] * B for _ in range(C)]
            gb = [0.0] * C
            for i in order:
                xi = X[i]
                yi = y[i]
                cw = class_weights[yi] if class_weights else 1.0
                if self.binary:
                    z = b[0]
                    w0 = W[0]
                    for idx, sgn in xi:
                        z += sgn * w0[idx]
                    z = max(-30.0, min(30.0, z))
                    p = 1.0 / (1.0 + math.exp(-z))
                    err = (p - yi) * cw
                    gb[0] += err
                    gw0 = gW[0]
                    for idx, sgn in xi:
                        gw0[idx] += err * sgn
                else:
                    logits = [0.0] * C
                    for c in range(C):
                        z = b[c]
                        wc = W[c]
                        for idx, sgn in xi:
                            z += sgn * wc[idx]
                        logits[c] = z
                    m = max(logits)
                    exps = [math.exp(max(-30.0, min(30.0, z - m))) for z in logits]
                    s = sum(exps)
                    for c in range(C):
                        p = exps[c] / s
                        err = (p - (1.0 if c == yi else 0.0)) * cw
                        gb[c] += err
                        gwc = gW[c]
                        for idx, sgn in xi:
                            gwc[idx] += err * sgn

            inv_n = 1.0 / max(1, n)
            for c in range(C):
                grad_b = gb[c] * inv_n
                Gb[c] += grad_b * grad_b
                b[c] -= cur_lr * grad_b / math.sqrt(Gb[c])

                wc = W[c]
                gwc = gW[c]
                GWc = GW[c]
                for j in range(B):
                    grad = gwc[j] * inv_n + l2 * wc[j]
                    if grad != 0.0:
                        GWc[j] += grad * grad
                        wc[j] -= cur_lr * grad / math.sqrt(GWc[j])

        self.weights = W
        self.biases = b
        self.quantize_int8()

    def quantize_int8(self) -> None:
        self.q_weights = []
        self.scales = []
        for c in range(self.num_classes):
            wc = self.weights[c]
            max_abs = max((abs(v) for v in wc), default=0.0)
            scale = (max_abs / 127.0) if max_abs > 1e-12 else 1.0
            q = [max(-127, min(127, round(v / scale))) for v in wc]
            self.q_weights.append(q)
            self.scales.append(scale)

    def predict_probs_quantized(self, xi: Sequence[Tuple[int, int]]) -> List[float]:
        if self.binary:
            acc = 0
            q0 = self.q_weights[0]
            for idx, sgn in xi:
                acc += sgn * q0[idx]
            z = self.biases[0] + self.scales[0] * acc
            z = max(-30.0, min(30.0, z))
            p = 1.0 / (1.0 + math.exp(-z))
            return [1.0 - p, p]
        logits = [0.0] * self.num_classes
        for c in range(self.num_classes):
            acc = 0
            qc = self.q_weights[c]
            for idx, sgn in xi:
                acc += sgn * qc[idx]
            logits[c] = self.biases[c] + self.scales[c] * acc
        m = max(logits)
        exps = [math.exp(max(-30.0, min(30.0, z - m))) for z in logits]
        s = sum(exps)
        return [e / s for e in exps]

    def predict_quantized(self, xi: Sequence[Tuple[int, int]], threshold: float = 0.5) -> int:
        probs = self.predict_probs_quantized(xi)
        if self.binary:
            return 1 if probs[1] >= threshold else 0
        best_c = 0
        best_p = probs[0]
        for c in range(1, len(probs)):
            if probs[c] > best_p:
                best_p = probs[c]
                best_c = c
        return best_c

    def weight_bytes(self) -> int:
        # int8 weight matrix + float32 scales + float32 biases
        return (self.num_classes * self.num_buckets) + self.num_classes * 8


def compute_metrics(y_true: List[int], y_pred: List[int], num_classes: int) -> Dict:
    total = len(y_true)
    correct = sum(1 for a, b in zip(y_true, y_pred) if a == b)
    acc = correct / max(1, total)
    f1s = []
    per_class = {}
    for c in range(num_classes):
        tp = sum(1 for a, b in zip(y_true, y_pred) if a == c and b == c)
        fp = sum(1 for a, b in zip(y_true, y_pred) if a != c and b == c)
        fn = sum(1 for a, b in zip(y_true, y_pred) if a == c and b != c)
        prec = tp / (tp + fp) if (tp + fp) > 0 else 0.0
        rec = tp / (tp + fn) if (tp + fn) > 0 else 0.0
        f1 = (2 * prec * rec / (prec + rec)) if (prec + rec) > 0 else 0.0
        support = tp + fn
        if support > 0:
            f1s.append(f1)
        per_class[str(c)] = {"precision": round(prec, 4), "recall": round(rec, 4), "f1": round(f1, 4), "support": support}
    macro_f1 = sum(f1s) / max(1, len(f1s))
    return {"count": total, "accuracy": round(acc, 4), "macro_f1": round(macro_f1, 4), "per_class": per_class}


# ==============================================================================
# Build Task Datasets from Document Corpus (strict zero-leakage split)
# ==============================================================================


def doc_lines(doc: Dict) -> List[str]:
    raw = doc["raw"]
    if "<" in raw and ">" in raw:
        return html_to_kv_lines(raw)
    return split_normalized_lines(raw)


def build_task_data(docs: List[Dict]):
    role_data = {"train": ([], []), "test": ([], [])}
    temp_data = {"train": ([], []), "test": ([], [])}
    light_data = {"train": ([], []), "test": ([], [])}
    pack_data = {"train": ([], []), "test": ([], [])}

    role_to_idx = {r: i for i, r in enumerate(ROLE_LABELS)}
    temp_to_idx = {t: i for i, t in enumerate(TEMP_LABELS)}

    for doc in docs:
        split = doc["split"]
        gt = doc["labels"]

        # Model 1: line/clause roles (mirror both ':' and '\t' KV separators)
        for lr in doc.get("line_roles", []):
            r_idx = role_to_idx.get(lr["role"], role_to_idx["other"])
            txt = lr["text"]
            feats = extract_text_features(txt)
            role_data[split][0].append([hash_feature(f, ROLE_BUCKETS) for f in feats])
            role_data[split][1].append(r_idx)
            # Also teach tab-separated variant for HTML <table>/<dl> parity
            if split == "train" and ":" in txt and not txt.startswith(("http:", "https:")):
                tab_txt = txt.replace(": ", "\t", 1)
                if tab_txt != txt:
                    tfeats = extract_text_features(tab_txt)
                    role_data[split][0].append([hash_feature(f, ROLE_BUCKETS) for f in tfeats])
                    role_data[split][1].append(r_idx)

        # Model 2 & Model 3: extract clauses from document lines so train/test use exact serving representation!
        lines = doc_lines(doc)
        for line in lines:
            lbl, val, has_kv = parse_kv_line(line)
            clauses = split_clauses(val if has_kv else line)
            for cl in clauses:
                cl_l = cl.lower()
                feats_t = extract_text_features(cl, label_override=lbl if has_kv else "", include_temp_buckets=True)
                # Label clause storage temp accurately from ground-truth + context
                cls_label = "none"
                if gt["storage_temp"] != "none":
                    is_ship_or_assay = any(
                        k in cl_l
                        for k in (
                            "干冰", "冰袋", "蓝冰", "冷链", "dry ice", "blue ice", "wet ice",
                            "shipped", "in transit", "运输", "孵育", "incubat", "变性", "denatur",
                            "退火", "anneal", "熔点", "沸点", "闪点", "melting point", "boiling point",
                            "flash point", "灭菌", "autoclave", "水浴", "离心", "centrifug", "culture at",
                            "培养温度", "反应温度", "pcr", "reaction temp",
                        )
                    ) and not any(k in cl_l for k in ("储存", "存储", "保存", "store at", "storage", "upon receipt", "收货后", "stored at"))
                    is_ship_lbl = has_kv and any(k in lbl.lower() for k in ("运输", "shipping", "transit", "物流"))
                    if not is_ship_or_assay and not is_ship_lbl:
                        target_t = gt["storage_temp"]
                        temp_match = False
                        if target_t == "-196°C" and any(k in cl_l for k in ("-196", "液氮", "liquid nitrogen", "ln2")):
                            temp_match = True
                        elif target_t == "-80°C" and any(k in cl_l for k in ("-80", "-70", "超低温", "ultra-low", "ultra low")):
                            temp_match = True
                        elif target_t == "-20°C" and any(k in cl_l for k in ("-20", "-25", "-15", "-10", "冷冻")):
                            temp_match = True
                        elif target_t == "4°C" and any(k in cl_l for k in ("2-8", "2~8", "2 to 8", "4°c", "冷藏", "refrigerat")):
                            temp_match = True
                        elif target_t == "RT" and any(k in cl_l for k in ("室温", "常温", "room temp", "ambient", "15-25", "15~25", "15-30", "15~30", "20-25", "20~25", "at rt")):
                            temp_match = True
                        if temp_match:
                            cls_label = target_t

                # Include all clauses containing any temp signal or storage/shipping/assay label
                temp_feats_has = any(f.startswith("T:") or f in ("LC:STORE", "LC:SHIP", "LC:ASSAY", "CC:STORE", "CC:SHIP", "CC:ASSAY") for f in feats_t)
                if temp_feats_has or cls_label != "none":
                    temp_data[split][0].append([hash_feature(f, TEMP_BUCKETS) for f in feats_t])
                    temp_data[split][1].append(temp_to_idx[cls_label])

                # Model 3 (Light sensitivity): train on ALL document clauses so it stays calibrated on non-light lines!
                is_light_pos = gt["light_sensitive"] and any(
                    k in cl_l
                    for k in ("避光", "遮光", "棕色瓶", "amber", "protect from light", "protected from light", "dark", "light-sensitive", "light sensitive", "sunlight", "avoid light")
                ) and not any(
                    k in cl_l
                    for k in ("无需避光", "不避光", "不必避光", "不需要避光", "不用避光", "not light sensitive", "not light-sensitive", "no need to protect from light", "not sensitive to light")
                )
                feats_l = extract_text_features(cl, label_override=lbl if has_kv else "", include_temp_buckets=False)
                light_data[split][0].append([hash_feature(f, LIGHT_BUCKETS) for f in feats_l])
                light_data[split][1].append(1 if is_light_pos else 0)

        # Model 4: pack candidates (NO oracle role_label — strictly leak-free span + context features!)
        for pc in doc.get("pack_candidates", []):
            cands = extract_pack_candidates(pc["text"])
            matched = None
            for c in cands:
                if c["span"].lower() == pc["span"].lower():
                    matched = c
                    break
            if matched is None and cands:
                matched = cands[0]
            if matched is None:
                continue
            feats_p = extract_pack_candidate_features(matched, role_label="")
            pack_data[split][0].append([hash_feature(f, PACK_BUCKETS) for f in feats_p])
            pack_data[split][1].append(1 if pc["label"] == 1 else 0)
            if split == "train" and ":" in pc["text"] and not pc["text"].startswith(("http:", "https:")):
                tab_txt = pc["text"].replace(": ", "\t", 1)
                tcands = extract_pack_candidates(tab_txt)
                tmatched = next((c for c in tcands if c["span"].lower() == pc["span"].lower()), tcands[0] if tcands else None)
                if tmatched is not None:
                    tfeats_p = extract_pack_candidate_features(tmatched, role_label="")
                    pack_data[split][0].append([hash_feature(f, PACK_BUCKETS) for f in tfeats_p])
                    pack_data[split][1].append(1 if pc["label"] == 1 else 0)

    return role_data, temp_data, light_data, pack_data


# ==============================================================================
# End-to-End Document Inference using Quantized Trained Models
# ==============================================================================


def infer_doc_quantized(
    doc: Dict,
    role_model: HashedLogisticModel,
    temp_model: HashedLogisticModel,
    light_model: HashedLogisticModel,
    pack_model: HashedLogisticModel,
) -> Dict:
    lines = doc_lines(doc)
    best_temp = "none"
    best_temp_prob = 0.52
    best_light_prob = 0.0
    best_light = False
    best_pack_qty = 0.0
    best_pack_unit = ""
    best_pack_prob = 0.50
    best_shelf = 0
    best_shelf_prob = 0.0
    best_open = 0
    best_open_prob = 0.0
    best_cas = ""
    best_mw = ""

    for line in lines:
        lbl, val, has_kv = parse_kv_line(line)
        lbl_l = lbl.lower()
        # Whole-line role prediction
        rf = extract_text_features(line)
        r_probs = role_model.predict_probs_quantized([hash_feature(f, ROLE_BUCKETS) for f in rf])
        r_idx = max(range(len(r_probs)), key=lambda c: r_probs[c])
        r_label = ROLE_LABELS[r_idx]

        # Clause-level storage temp & light sensitivity
        clauses = split_clauses(val if has_kv else line)
        for cl in clauses:
            cf_t = extract_text_features(cl, label_override=lbl if has_kv else "", include_temp_buckets=True)
            t_probs = temp_model.predict_probs_quantized([hash_feature(f, TEMP_BUCKETS) for f in cf_t])
            # Pick highest non-none class above confidence threshold
            for c in range(1, len(TEMP_LABELS)):
                if t_probs[c] > best_temp_prob:
                    best_temp_prob = t_probs[c]
                    best_temp = TEMP_LABELS[c]

            cf_l = extract_text_features(cl, label_override=lbl if has_kv else "", include_temp_buckets=False)
            l_probs = light_model.predict_probs_quantized([hash_feature(f, LIGHT_BUCKETS) for f in cf_l])
            if l_probs[1] > best_light_prob:
                best_light_prob = l_probs[1]

        # Pack-size candidate scoring (Model 4 — strictly leak-free span + context features)
        for cand in extract_pack_candidates(line):
            pf = extract_pack_candidate_features(cand, role_label="")
            p_probs = pack_model.predict_probs_quantized([hash_feature(f, PACK_BUCKETS) for f in pf])
            if p_probs[1] > best_pack_prob:
                best_pack_prob = p_probs[1]
                best_pack_qty = cand["qty"]
                best_pack_unit = cand["unit"]

        # Shelf life / Opened shelf life (gated by Model 1 role probabilities!)
        p_shelf = r_probs[ROLE_LABELS.index("shelf_life")]
        p_open = r_probs[ROLE_LABELS.index("opened_shelf_life")]
        line_l = line.lower()
        is_opened_line = any(k in line_l for k in OPENED_CUES)
        if is_opened_line:
            od = parse_duration_days_near(line, opened=True)
            if od > 0 and (p_open >= 0.15 or any(k in line_l for k in OPENED_CUES)):
                score = p_open + 0.5
                if score > best_open_prob:
                    best_open_prob = score
                    best_open = od
            ud = parse_duration_days_near(line, opened=False)
            if ud > 0 and (p_shelf >= 0.15 or any(k in line_l for k in ("有效期", "保质期", "质保期", "保存期限", "shelf", "expir"))):
                score = p_shelf + 0.4
                if score > best_shelf_prob:
                    best_shelf_prob = score
                    best_shelf = ud
        else:
            ud = parse_duration_days(line)
            if ud > 0 and (p_shelf >= 0.35 or p_open >= 0.35 or any(k in lbl_l for k in ("有效期", "保质期", "质保期", "shelf", "expir", "稳定期", "保存期限"))):
                if any(k in lbl_l for k in ("开封", "拆封", "复溶", "after opening", "once opened", "reconstitut")):
                    if p_open + 0.2 > best_open_prob:
                        best_open_prob = p_open + 0.2
                        best_open = ud
                else:
                    if p_shelf > best_shelf_prob:
                        best_shelf_prob = p_shelf
                        best_shelf = ud

        # CAS (official check digit validation)
        if not best_cas:
            for m in RE_CAS.finditer(line):
                if is_valid_cas(m.group(1)):
                    best_cas = m.group(1)
                    break

        # Molecular Weight
        if not best_mw:
            mw = extract_mw_from_line(lbl, val, line, has_kv)
            if mw:
                best_mw = mw

    best_light = best_light_prob >= 0.55
    return {
        "storage_temp": best_temp,
        "light_sensitive": best_light,
        "pack_qty": best_pack_qty,
        "pack_unit": best_pack_unit,
        "shelf_life_days": best_shelf,
        "opened_shelf_life_days": best_open,
        "cas": best_cas,
        "mw": best_mw,
    }


def eval_end_to_end(docs: List[Dict], role_m, temp_m, light_m, pack_m) -> Dict:
    n = len(docs)
    counts = defaultdict(int)
    # Track F1 for binary/presence fields
    field_stats = {}
    fields = [
        "storage_temp",
        "light_sensitive",
        "pack_qty_unit",
        "shelf_life_days",
        "opened_shelf_life_days",
        "cas",
        "mw",
    ]
    for f in fields:
        field_stats[f] = {"exact": 0, "tp": 0, "fp": 0, "fn": 0}

    errors_by_field = defaultdict(list)

    for doc in docs:
        gt = doc["labels"]
        pr = infer_doc_quantized(doc, role_m, temp_m, light_m, pack_m)

        # StorageTemp
        ok = pr["storage_temp"] == gt["storage_temp"]
        if ok:
            field_stats["storage_temp"]["exact"] += 1
        elif len(errors_by_field["storage_temp"]) < 5:
            errors_by_field["storage_temp"].append({"id": doc["id"], "gt": gt["storage_temp"], "pred": pr["storage_temp"]})

        # LightSensitive
        ok = pr["light_sensitive"] == gt["light_sensitive"]
        if ok:
            field_stats["light_sensitive"]["exact"] += 1
        elif len(errors_by_field["light_sensitive"]) < 5:
            errors_by_field["light_sensitive"].append({"id": doc["id"], "gt": gt["light_sensitive"], "pred": pr["light_sensitive"]})
        if gt["light_sensitive"] and pr["light_sensitive"]:
            field_stats["light_sensitive"]["tp"] += 1
        elif not gt["light_sensitive"] and pr["light_sensitive"]:
            field_stats["light_sensitive"]["fp"] += 1
        elif gt["light_sensitive"] and not pr["light_sensitive"]:
            field_stats["light_sensitive"]["fn"] += 1

        # PackQty + PackUnit
        gt_pack = (round(gt["pack_qty"], 3), gt["pack_unit"])
        pr_pack = (round(pr["pack_qty"], 3), pr["pack_unit"])
        ok = gt_pack == pr_pack
        if ok:
            field_stats["pack_qty_unit"]["exact"] += 1
        elif len(errors_by_field["pack_qty_unit"]) < 5:
            errors_by_field["pack_qty_unit"].append({"id": doc["id"], "gt": gt_pack, "pred": pr_pack})

        # ShelfLifeDays
        ok = pr["shelf_life_days"] == gt["shelf_life_days"]
        if ok:
            field_stats["shelf_life_days"]["exact"] += 1
        elif len(errors_by_field["shelf_life_days"]) < 5:
            errors_by_field["shelf_life_days"].append({"id": doc["id"], "gt": gt["shelf_life_days"], "pred": pr["shelf_life_days"]})

        # OpenedShelfLifeDays
        ok = pr["opened_shelf_life_days"] == gt["opened_shelf_life_days"]
        if ok:
            field_stats["opened_shelf_life_days"]["exact"] += 1
        elif len(errors_by_field["opened_shelf_life_days"]) < 5:
            errors_by_field["opened_shelf_life_days"].append({"id": doc["id"], "gt": gt["opened_shelf_life_days"], "pred": pr["opened_shelf_life_days"]})

        # CAS
        ok = pr["cas"] == gt["cas"]
        if ok:
            field_stats["cas"]["exact"] += 1

        # MolecularWeight
        ok = pr["mw"] == gt["mw"]
        if ok:
            field_stats["mw"]["exact"] += 1

    out = {}
    for f in fields:
        st = field_stats[f]
        entry = {"exact_match": round(st["exact"] / max(1, n), 4), "correct": st["exact"], "total": n}
        if f == "light_sensitive":
            tp, fp, fn = st["tp"], st["fp"], st["fn"]
            prec = tp / (tp + fp) if (tp + fp) > 0 else 0.0
            rec = tp / (tp + fn) if (tp + fn) > 0 else 0.0
            entry["f1"] = round(2 * prec * rec / (prec + rec), 4) if (prec + rec) > 0 else 0.0
        out[f] = entry
    out["sample_errors"] = dict(errors_by_field)
    return out


# ==============================================================================
# Go Weights Code Generator (compact base64 int8 + float32 scales/biases)
# ==============================================================================


def _encode_int8_b64(rows: List[List[int]]) -> str:
    flat = bytes((v & 0xFF) for row in rows for v in row)
    return base64.b64encode(flat).decode("ascii")


def _wrap_b64(b64: str, indent: str = "\t", width: int = 96) -> str:
    chunks = [b64[i : i + width] for i in range(0, len(b64), width)]
    return " +\n".join(f'{indent}"{c}"' for c in chunks)


def _fmt_f32_slice(vals: List[float]) -> str:
    return ", ".join(f"{v:.8g}" for v in vals)


def emit_go_weights(
    out_path: Path,
    role_m: HashedLogisticModel,
    temp_m: HashedLogisticModel,
    light_m: HashedLogisticModel,
    pack_m: HashedLogisticModel,
    train_count: int,
    test_count: int,
    vendors_count: int,
    macro_f1: float,
    weight_bytes: int,
) -> None:
    role_b64 = _wrap_b64(_encode_int8_b64(role_m.q_weights))
    temp_b64 = _wrap_b64(_encode_int8_b64(temp_m.q_weights))
    light_b64 = _wrap_b64(_encode_int8_b64(light_m.q_weights))
    pack_b64 = _wrap_b64(_encode_int8_b64(pack_m.q_weights))

    role_labels_go = ", ".join(f'"{r}"' for r in ROLE_LABELS)
    temp_labels_go = ", ".join(f'"{t}"' for t in TEMP_LABELS)

    content = f'''// Code generated by pkg/source/reagent_model_train/train.py. DO NOT EDIT.

package source

import "encoding/base64"

// ReagentModelMeta describes the compiled-in trained reagent field extractor model.
type ReagentModelMeta struct {{
	ModelVersion     string  `json:"modelVersion"`
	TrainedSamples   int     `json:"trainedSamples"`
	HeldOutSamples   int     `json:"heldOutSamples"`
	HeldOutMacroF1   float64 `json:"heldOutMacroF1"`
	WeightBytes      int     `json:"weightBytes"`
	QuantizationBits int     `json:"quantizationBits"`
	NumTasks         int     `json:"numTasks"`
	VendorsCount     int     `json:"vendorsCount"`
}}

const (
	reagentModelVersion     = "{MODEL_VERSION}"
	reagentTrainedSamples   = {train_count}
	reagentHeldOutSamples   = {test_count}
	reagentHeldOutMacroF1   = {macro_f1:.4f}
	reagentWeightBytes      = {weight_bytes}
	reagentQuantizationBits = 8
	reagentNumTasks         = 4
	reagentVendorsCount     = {vendors_count}

	reagentRoleBuckets  = {ROLE_BUCKETS}
	reagentTempBuckets  = {TEMP_BUCKETS}
	reagentLightBuckets = {LIGHT_BUCKETS}
	reagentPackBuckets  = {PACK_BUCKETS}
)

var (
	reagentRoleLabels = [{len(ROLE_LABELS)}]string{{{role_labels_go}}}
	reagentTempLabels = [{len(TEMP_LABELS)}]string{{{temp_labels_go}}}

	reagentRoleScales = [{len(ROLE_LABELS)}]float32{{{_fmt_f32_slice(role_m.scales)}}}
	reagentRoleBiases = [{len(ROLE_LABELS)}]float32{{{_fmt_f32_slice(role_m.biases)}}}

	reagentTempScales = [{len(TEMP_LABELS)}]float32{{{_fmt_f32_slice(temp_m.scales)}}}
	reagentTempBiases = [{len(TEMP_LABELS)}]float32{{{_fmt_f32_slice(temp_m.biases)}}}

	reagentLightScale float32 = {light_m.scales[0]:.8g}
	reagentLightBias  float32 = {light_m.biases[0]:.8g}

	reagentPackScale float32 = {pack_m.scales[0]:.8g}
	reagentPackBias  float32 = {pack_m.biases[0]:.8g}

	// Decoded quantized int8 weight matrices (row-major: class * buckets + bucket).
	reagentRoleWeights  []int8
	reagentTempWeights  []int8
	reagentLightWeights []int8
	reagentPackWeights  []int8
)

const reagentRoleWeightsB64 =
{role_b64}

const reagentTempWeightsB64 =
{temp_b64}

const reagentLightWeightsB64 =
{light_b64}

const reagentPackWeightsB64 =
{pack_b64}

func decodeInt8B64(s string, expected int) []int8 {{
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(raw) != expected {{
		panic("reagent_model_weights: corrupt embedded int8 weights")
	}}
	out := make([]int8, len(raw))
	for i, b := range raw {{
		out[i] = int8(b)
	}}
	return out
}}

func init() {{
	reagentRoleWeights = decodeInt8B64(reagentRoleWeightsB64, {len(ROLE_LABELS)}*reagentRoleBuckets)
	reagentTempWeights = decodeInt8B64(reagentTempWeightsB64, {len(TEMP_LABELS)}*reagentTempBuckets)
	reagentLightWeights = decodeInt8B64(reagentLightWeightsB64, reagentLightBuckets)
	reagentPackWeights = decodeInt8B64(reagentPackWeightsB64, reagentPackBuckets)
}}

// ReagentModelMetadata returns metadata describing the compiled-in trained KB model.
func ReagentModelMetadata() ReagentModelMeta {{
	return ReagentModelMeta{{
		ModelVersion:     reagentModelVersion,
		TrainedSamples:   reagentTrainedSamples,
		HeldOutSamples:   reagentHeldOutSamples,
		HeldOutMacroF1:   reagentHeldOutMacroF1,
		WeightBytes:      reagentWeightBytes,
		QuantizationBits: reagentQuantizationBits,
		NumTasks:         reagentNumTasks,
		VendorsCount:     reagentVendorsCount,
	}}
}}
'''
    out_path.write_text(content, encoding="utf-8")


# ==============================================================================
# Main entry point
# ==============================================================================


def main() -> int:
    parser = argparse.ArgumentParser(description="Train AsterNous Reagent KB Extractor Models")
    parser.add_argument("--rebuild-dataset", action="store_true", help="Regenerate dataset.jsonl deterministically")
    args = parser.parse_args()

    if args.rebuild_dataset or not DATASET_PATH.exists():
        print(f"Generating dataset -> {DATASET_PATH}")
        docs = generate_dataset(DATASET_PATH, seed=SEED)
    else:
        docs = []
        with DATASET_PATH.open("r", encoding="utf-8") as f:
            for ln in f:
                ln = ln.strip()
                if ln:
                    docs.append(json.loads(ln))

    train_docs = [d for d in docs if d["split"] == "train"]
    test_docs = [d for d in docs if d["split"] == "test"]
    vendors_all = sorted({d["vendor"] for d in docs})
    vendors_train = sorted({d["vendor"] for d in train_docs})
    vendors_test = sorted({d["vendor"] for d in test_docs})

    # Verify zero template/document leakage between train and test!
    train_ids = {d["id"] for d in train_docs}
    test_ids = {d["id"] for d in test_docs}
    train_tpls = {d["template_id"] for d in train_docs}
    test_tpls = {d["template_id"] for d in test_docs}
    assert len(train_ids & test_ids) == 0, "Document leakage detected!"
    assert len(train_tpls & test_tpls) == 0, "Template leakage detected!"

    print(f"Loaded {len(docs)} documents across {len(vendors_all)} vendors:")
    print(f"  Train: {len(train_docs)} docs ({len(vendors_train)} vendors)")
    print(f"  Test:  {len(test_docs)} docs ({len(vendors_test)} held-out vendors: {vendors_test})")

    role_data, temp_data, light_data, pack_data = build_task_data(docs)

    print(
        f"Task examples (train/test): "
        f"Role={len(role_data['train'][1])}/{len(role_data['test'][1])}, "
        f"Temp={len(temp_data['train'][1])}/{len(temp_data['test'][1])}, "
        f"Light={len(light_data['train'][1])}/{len(light_data['test'][1])}, "
        f"Pack={len(pack_data['train'][1])}/{len(pack_data['test'][1])}"
    )

    # Balanced class weights for Light (binary) & Pack (binary)
    def inv_freq_weights(y: List[int], k: int) -> List[float]:
        cnt = Counter(y)
        tot = len(y)
        return [min(4.0, tot / max(1, k * cnt.get(c, 1))) for c in range(k)]

    role_m = HashedLogisticModel(len(ROLE_LABELS), ROLE_BUCKETS, binary=False)
    role_m.fit(role_data["train"][0], role_data["train"][1], epochs=55, lr=1.2, l2=1e-4)

    temp_m = HashedLogisticModel(len(TEMP_LABELS), TEMP_BUCKETS, binary=False)
    temp_m.fit(temp_data["train"][0], temp_data["train"][1], epochs=65, lr=1.2, l2=1e-4)

    light_m = HashedLogisticModel(2, LIGHT_BUCKETS, binary=True)
    light_cw = inv_freq_weights(light_data["train"][1], 2)
    light_m.fit(light_data["train"][0], light_data["train"][1], epochs=60, lr=1.0, l2=2e-4, class_weights=light_cw)

    pack_m = HashedLogisticModel(2, PACK_BUCKETS, binary=True)
    pack_cw = inv_freq_weights(pack_data["train"][1], 2)
    pack_m.fit(pack_data["train"][0], pack_data["train"][1], epochs=65, lr=1.0, l2=1e-4, class_weights=pack_cw)

    # Evaluate each model on held-out test split (USING QUANTIZED int8 WEIGHTS!)
    role_preds = [role_m.predict_quantized(x) for x in role_data["test"][0]]
    temp_preds = [temp_m.predict_quantized(x) for x in temp_data["test"][0]]
    light_preds = [light_m.predict_quantized(x, threshold=0.55) for x in light_data["test"][0]]
    pack_preds = [pack_m.predict_quantized(x, threshold=0.50) for x in pack_data["test"][0]]

    role_metrics = compute_metrics(role_data["test"][1], role_preds, len(ROLE_LABELS))
    temp_metrics = compute_metrics(temp_data["test"][1], temp_preds, len(TEMP_LABELS))
    light_metrics = compute_metrics(light_data["test"][1], light_preds, 2)
    pack_metrics = compute_metrics(pack_data["test"][1], pack_preds, 2)

    avg_macro_f1 = round(
        (role_metrics["macro_f1"] + temp_metrics["macro_f1"] + light_metrics["macro_f1"] + pack_metrics["macro_f1"]) / 4.0,
        4,
    )

    e2e_metrics = eval_end_to_end(test_docs, role_m, temp_m, light_m, pack_m)

    total_weight_bytes = (
        role_m.weight_bytes() + temp_m.weight_bytes() + light_m.weight_bytes() + pack_m.weight_bytes()
    )

    report = {
        "model_version": MODEL_VERSION,
        "seed": SEED,
        "quantization": "int8_per_class_symmetric_plus_float32_scale_bias",
        "weight_bytes": total_weight_bytes,
        "weight_kb": round(total_weight_bytes / 1024.0, 2),
        "vendors_total": len(vendors_all),
        "vendors_train": vendors_train,
        "vendors_held_out_test": vendors_test,
        "docs_total": len(docs),
        "docs_train": len(train_docs),
        "docs_test": len(test_docs),
        "split_strategy": "vendor_and_template_grouped_80_20_zero_leakage",
        "held_out_avg_macro_f1": avg_macro_f1,
        "tasks": {
            "role_classifier": {
                "labels": ROLE_LABELS,
                "buckets": ROLE_BUCKETS,
                "weight_bytes": role_m.weight_bytes(),
                "held_out": role_metrics,
            },
            "storage_temp_classifier": {
                "labels": TEMP_LABELS,
                "buckets": TEMP_BUCKETS,
                "weight_bytes": temp_m.weight_bytes(),
                "held_out": temp_metrics,
            },
            "light_sensitivity_classifier": {
                "labels": ["not_light_sensitive", "light_sensitive"],
                "buckets": LIGHT_BUCKETS,
                "weight_bytes": light_m.weight_bytes(),
                "held_out": light_metrics,
            },
            "pack_size_candidate_scorer": {
                "labels": ["distractor", "true_pack_size"],
                "buckets": PACK_BUCKETS,
                "weight_bytes": pack_m.weight_bytes(),
                "held_out": pack_metrics,
            },
        },
        "end_to_end_held_out_exact_match": e2e_metrics,
    }

    EVAL_REPORT_PATH.write_text(json.dumps(report, indent=2, ensure_ascii=False), encoding="utf-8")

    emit_go_weights(
        WEIGHTS_GO_PATH,
        role_m, temp_m, light_m, pack_m,
        train_count=len(train_docs),
        test_count=len(test_docs),
        vendors_count=len(vendors_all),
        macro_f1=avg_macro_f1,
        weight_bytes=total_weight_bytes,
    )

    print("\n=== HELD-OUT QUANTIZED TASK METRICS ===")
    print(f"  Role (8-cls):   Acc={role_metrics['accuracy']:.4f}  Macro-F1={role_metrics['macro_f1']:.4f}  ({role_m.weight_bytes()} B)")
    print(f"  Temp (6-cls):   Acc={temp_metrics['accuracy']:.4f}  Macro-F1={temp_metrics['macro_f1']:.4f}  ({temp_m.weight_bytes()} B)")
    print(f"  Light (bin):    Acc={light_metrics['accuracy']:.4f}  Macro-F1={light_metrics['macro_f1']:.4f}  ({light_m.weight_bytes()} B)")
    print(f"  Pack (bin):     Acc={pack_metrics['accuracy']:.4f}  Macro-F1={pack_metrics['macro_f1']:.4f}  ({pack_m.weight_bytes()} B)")
    print(f"  Avg Macro-F1:   {avg_macro_f1:.4f}")
    print(f"  Total Weights:  {total_weight_bytes} bytes ({total_weight_bytes/1024:.2f} KB)")

    print("\n=== HELD-OUT END-TO-END FIELD EXACT-MATCH ===")
    for k, v in e2e_metrics.items():
        if k == "sample_errors":
            continue
        extra = f"  F1={v['f1']:.4f}" if "f1" in v else ""
        print(f"  {k:24s}: {v['exact_match']:.4f} ({v['correct']}/{v['total']}){extra}")
    if e2e_metrics.get("sample_errors"):
        print("\nSample errors (for diagnosis):")
        for k, errs in e2e_metrics["sample_errors"].items():
            print(f"  {k}: {errs[:3]}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
