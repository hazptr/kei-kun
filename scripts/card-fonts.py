#!/usr/bin/env python3
"""Builds the cards' fonts: internal/card/fonts/ (docs/cards.md).

Usage: card-fonts.py <download directory> <output directory>

Needs fonttools. The download directory holds the upstream files under the names in SOURCES; each
is checked against its SHA-256, pinned to one weight and cut to the characters the cards draw.
Only run to change the set: the results are committed.
"""

import hashlib
import os
import sys

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib import instancer

GF = "https://raw.githubusercontent.com/google/fonts/main/ofl/"
# name: (URL, SHA-256)
SOURCES = {
    "Inter.ttf": (
        GF + "inter/Inter%5Bopsz,wght%5D.ttf",
        "29160a80ff49ddcab2c97711247e08b1fab27a484a329ce8b813d820dc559031",
    ),
    "NotoSans.ttf": (
        GF + "notosans/NotoSans%5Bwdth,wght%5D.ttf",
        "bfb7bb691513f12e734dc346c03a03f784912432d7e3fa8e56efcf906fe86b3d",
    ),
    "NotoSansArabic.ttf": (
        GF + "notosansarabic/NotoSansArabic%5Bwdth,wght%5D.ttf",
        "63111b5b2e074dd48cc67692e0a2726d86ee94c1c37fe8598257b7b4e87e869e",
    ),
    "NotoSansArmenian.ttf": (
        GF + "notosansarmenian/NotoSansArmenian%5Bwdth,wght%5D.ttf",
        "0870908d8318435a5daf1cd280ae15063f990cd9ad60f3e94c734ce9e1ffef71",
    ),
    "NotoSansBengali.ttf": (
        GF + "notosansbengali/NotoSansBengali%5Bwdth,wght%5D.ttf",
        "dcd42978094e584a849c84a51450eeac40c8826057d566ea6d4b9627a403a05a",
    ),
    "NotoSansCJKjp-Medium.otf": (
        "https://raw.githubusercontent.com/notofonts/noto-cjk/main/Sans/OTF/Japanese/NotoSansCJKjp-Medium.otf",
        "dd523e580e3413c480b2d701bf64e534c20f8419e3cfb6a44c2bdcd8d2a6c052",
    ),
    "NotoSansDevanagari.ttf": (
        GF + "notosansdevanagari/NotoSansDevanagari%5Bwdth,wght%5D.ttf",
        "14ec4af41f27482216d1c2229f417ff9b1425e1babb014e57d1d40d03229853e",
    ),
    "NotoSansGeorgian.ttf": (
        GF + "notosansgeorgian/NotoSansGeorgian%5Bwdth,wght%5D.ttf",
        "dc591156f36842d38996c4a7a17fee9bb58e45da3e2cac7a31b7d33de700adb9",
    ),
    "NotoSansGujarati.ttf": (
        GF + "notosansgujarati/NotoSansGujarati%5Bwdth,wght%5D.ttf",
        "9901d8552f1dd5d2c50dbd4caa6f6e174e74e8264f06594ab259ae6e7b1ac428",
    ),
    "NotoSansGurmukhi.ttf": (
        GF + "notosansgurmukhi/NotoSansGurmukhi%5Bwdth,wght%5D.ttf",
        "1e6f728fa620e566f842d81e220265813faa12771214765d289c98e035adc5f2",
    ),
    "NotoSansHebrew.ttf": (
        GF + "notosanshebrew/NotoSansHebrew%5Bwdth,wght%5D.ttf",
        "7ef36a2c3593758cdb622e1bdef4f84523e92fbc3ccc667438dd80ff54c2de88",
    ),
    "NotoSansJavanese.ttf": (
        GF + "notosansjavanese/NotoSansJavanese%5Bwght%5D.ttf",
        "0bcb88de05a855aec38471d6317e860fa2a40d1c3ca93f2736b7c34ad9288d90",
    ),
    "NotoSansKannada.ttf": (
        GF + "notosanskannada/NotoSansKannada%5Bwdth,wght%5D.ttf",
        "cca4f3b3a8cb12fb261f1b43baf5d2f7f59d90fe123d41f0065ed3a183997ec9",
    ),
    "NotoSansKhmer.ttf": (
        GF + "notosanskhmer/NotoSansKhmer%5Bwdth,wght%5D.ttf",
        "f37a8431a0c5d5ed2f81a767417546aca576a81fb7eff9c924d46aecf828f2ca",
    ),
    "NotoSansLao.ttf": (
        GF + "notosanslao/NotoSansLao%5Bwdth,wght%5D.ttf",
        "9608b94603a82d09a8038946f9775242f99e3b3459b7f1e4d5b335b578cd7ab3",
    ),
    "NotoSansMalayalam.ttf": (
        GF + "notosansmalayalam/NotoSansMalayalam%5Bwdth,wght%5D.ttf",
        "312e0e7c3cc15fa09eb42a8f749eeb246b593ed420e3c81aafe8d910c3a6fb56",
    ),
    "NotoSansMath.ttf": (
        GF + "notosansmath/NotoSansMath-Regular.ttf",
        "3f495fe933c06786e4d5f6d86b8ee70b6753a68ee3b9d87528726de0f6e2c47d",
    ),
    "NotoSansMyanmar.ttf": (
        GF + "notosansmyanmar/NotoSansMyanmar%5Bwdth,wght%5D.ttf",
        "7abbbfbe2514105d7ce94937aee3feb2ba89b73a256c8b77b5866bd9b83e32ec",
    ),
    "NotoSansSinhala.ttf": (
        GF + "notosanssinhala/NotoSansSinhala%5Bwdth,wght%5D.ttf",
        "9bd93e407a278075be403324063bc94a7e306c44de4df81214e932330c22eecf",
    ),
    "NotoSansSymbols.ttf": (
        GF + "notosanssymbols/NotoSansSymbols%5Bwght%5D.ttf",
        "f7e7e04b4a24b6c78893d50cbfd2b2f6cae49617ab047bfef668d252adb128f7",
    ),
    "NotoSansSymbols2.ttf": (
        GF + "notosanssymbols2/NotoSansSymbols2-Regular.ttf",
        "7d5fb73b7ca67a6798101741f5d280a3d016a56a197afcd4199dbb57b4b82a21",
    ),
    "NotoSansTamil.ttf": (
        GF + "notosanstamil/NotoSansTamil%5Bwdth,wght%5D.ttf",
        "aa3a9b321f4b0bb2c40203ffbde9af89713227866e0e13f76e5b9eeea727cf88",
    ),
    "NotoSansTelugu.ttf": (
        GF + "notosanstelugu/NotoSansTelugu%5Bwdth,wght%5D.ttf",
        "e618af7bf999df192ed4f388eba2e563f2b5015034e9cbb317b5bd793bd7334d",
    ),
    "NotoSansThai.ttf": (
        GF + "notosansthai/NotoSansThai%5Bwdth,wght%5D.ttf",
        "5a1c559bb539583c8a1fd99d1c5b9491e5e14478c9cd2bd0970d5c3096cc9ef8",
    ),
    "Twemoji.ttf": (
        "https://github.com/mozilla/twemoji-colr/releases/download/v0.7.0/Twemoji.Mozilla.ttf",
        "6d90152ee0d29e82fe2a87793af5aa4b7ad13e6538360889e141e81ed299ee8e",
    ),
}

WEIGHT = {"wght": 600, "wdth": 100, "opsz": 14}
UI = ("kern", "mark", "mkmk", "ccmp", "locl", "liga", "calt", "tnum")


def chars(*ranges):
    out = set()
    for r in ranges:
        out.update(range(r[0], r[1] + 1) if isinstance(r, tuple) else (r,))
    return out


def charset(codec):
    """The characters of a double-byte national character set."""
    out = set()
    for hi in range(0x81, 0xFF):
        for lo in range(0x40, 0xFF):
            try:
                t = bytes([hi, lo]).decode(codec)
            except UnicodeDecodeError:
                continue
            if len(t) == 1:
                out.add(ord(t))
    return out


def make(src, out, name, source, axes, want, features):
    path = os.path.join(src, source)
    with open(path, "rb") as f:
        if (sum_ := hashlib.sha256(f.read()).hexdigest()) != SOURCES[source][1]:
            sys.exit(f"{source}: sha256 {sum_}")
    font = TTFont(path)
    if "fvar" in font:
        at = {a.axisTag: axes.get(a.axisTag, a.defaultValue) for a in font["fvar"].axes}
        font = instancer.instantiateVariableFont(font, at)
    o = subset.Options()
    o.hinting = False
    o.layout_features = list(features)
    o.name_IDs = [0, 1, 2, 13, 14]  # copyright, names, licence
    o.name_languages = [0x409]
    o.notdef_outline = True
    o.drop_tables += ["STAT", "meta", "DSIG", "MATH", "gasp", "VORG", "vhea", "vmtx", "FFTM"]
    have = set(font.getBestCmap()) & want
    s = subset.Subsetter(o)
    s.populate(unicodes=have)
    s.subset(font)
    to = os.path.join(out, name)
    font.save(to)
    print(f"{os.path.getsize(to) / 1024:7.0f} KiB {len(have):6d} characters  {name}")
    return have


def main():
    src, out = sys.argv[1:3]

    def do(name, source, want, axes=WEIGHT, features=("*",)):
        return make(src, out, name, source, axes, want, features)

    inter = do(
        "Inter-SemiBold.ttf",
        "Inter.ttf",
        chars((0x20, 0x52F), (0x1E00, 0x218F), (0x2190, 0x21FF)),
        features=UI,
    )
    text = chars((0x20, 0x17F), (0x370, 0x3FF), (0x400, 0x45F), (0x2010, 0x2027), 0x20AC)
    do("Inter-Medium.ttf", "Inter.ttf", text, {**WEIGHT, "wght": 500}, UI)
    display = {"wght": 800, "opsz": 32}
    do("InterDisplay-ExtraBold.ttf", "Inter.ttf", chars((0x20, 0x17F), 0x2019, 0x202F), display, UI)
    latin = chars((0xA0, 0x52F), (0x1D00, 0x218F), (0x2C60, 0x2C7F), (0xA640, 0xA69F))
    latin |= chars((0xA700, 0xA7FF), (0xAB30, 0xAB6F), (0xFB00, 0xFB06))
    # The combining marks stay: a cluster is drawn from one font.
    do("NotoSans-SemiBold.ttf", "NotoSans.ttf", (latin - inter) | chars((0x300, 0x36F), 0x25CC), features=UI)
    joiners = chars(0x200C, 0x200D, 0x25CC)
    for script, blocks in {
        "Arabic": ((0x600, 0x6FF), (0x750, 0x77F), (0x870, 0x8FF), (0xFB50, 0xFDFF), (0xFE70, 0xFEFC)),
        "Hebrew": ((0x590, 0x5FF), (0xFB1D, 0xFB4F)),
        "Thai": ((0xE00, 0xE7F),),
        "Lao": ((0xE80, 0xEFF),),
        "Devanagari": ((0x900, 0x97F), (0xA8E0, 0xA8FF)),
        "Bengali": ((0x980, 0x9FF),),
        "Gurmukhi": ((0xA00, 0xA7F),),
        "Gujarati": ((0xA80, 0xAFF),),
        "Tamil": ((0xB80, 0xBFF),),
        "Telugu": ((0xC00, 0xC7F),),
        "Kannada": ((0xC80, 0xCFF),),
        "Malayalam": ((0xD00, 0xD7F),),
        "Sinhala": ((0xD80, 0xDFF),),
        "Myanmar": ((0x1000, 0x109F),),
        "Khmer": ((0x1780, 0x17FF),),
        "Georgian": ((0x10A0, 0x10FF), (0x1C90, 0x1CBF)),
        "Armenian": ((0x530, 0x58F),),
        # Its punctuation only, which names use as ornament.
        "Javanese": ((0xA9C1, 0xA9CD),),
    }.items():
        do(f"NotoSans{script}.ttf", f"NotoSans{script}.ttf", chars(*blocks) | joiners)
    # The letters of the national character sets (Japanese forms) and every Hangul syllable.
    cjk = set().union(*map(charset, ("gb2312", "shift_jis", "euc_jp", "big5", "euc_kr")))
    cjk = {c for c in cjk if c >= 0x2E80}
    cjk |= chars((0x1100, 0x11FF), (0x3000, 0x33FF), (0xAC00, 0xD7A3), (0xFF00, 0xFFEF))
    do("NotoSansCJKjp-Medium.otf", "NotoSansCJKjp-Medium.otf", cjk, features=("ccmp", "mark", "ljmo", "vjmo", "tjmo"))
    # Boxes and upright brackets, which faces made of characters use: apart from the letters, to be read alone.
    do("NotoSansCJKjp-Boxes.otf", "NotoSansCJKjp-Medium.otf", chars((0x2500, 0x259F), (0xFE30, 0xFE4F)), features=())
    operators = chars((0x2190, 0x23FF), (0x27C0, 0x27EF))
    maths = operators | chars((0x2100, 0x214F), (0x1D400, 0x1D7FF))
    do("NotoSansMath.ttf", "NotoSansMath.ttf", maths, features=("ccmp",))
    symbols = chars((0x2000, 0x2BFF))
    do("NotoSansSymbols.ttf", "NotoSansSymbols.ttf", symbols | chars((0x1F100, 0x1F1FF)), features=("ccmp", "mark"))
    ornaments = chars((0x1F000, 0x1F0FF), (0x1F650, 0x1F67F), (0x1F780, 0x1F7FF))
    do("NotoSansSymbols2.ttf", "NotoSansSymbols2.ttf", symbols | ornaments, features=("ccmp", "mark"))
    do("Twemoji.ttf", "Twemoji.ttf", chars((0x20, 0x1FFFF), (0xE0000, 0xE007F)))


if __name__ == "__main__":
    main()
