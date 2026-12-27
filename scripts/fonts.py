#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Makes the fonts in internal/render/fonts from the ones their authors publish.

    uv run --with fonttools==4.69.1 --with skia-pathops scripts/fonts.py DIR

DIR has Grenze.ttf (github.com/Omnibus-Type/Grenze) and NationalPark.ttf
(github.com/benhoepner/National-Park), both variable, and routed-gothic.ttf (webonastick.com).

Dear ImGui draws one fixed weight of a font and knows no OpenType features. So each weight that is
used becomes a font of its own, with the digits of the feature "tnum" and without the tables that
ImGui does not read. Those digits are equally wide in Grenze, but not in National Park, so what has
to stay below each other is set in Routed Gothic. Routed Gothic is copied as it is: its name is
reserved, so a changed one could not keep it. This needs to run only for another weight or a
newer font.
"""
import pathlib
import shutil
import sys

from fontTools.subset import Options, Subsetter
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import OverlapMode, instantiateVariableFont

WEIGHTS = {"Grenze": [400, 600], "NationalPark": [500, 550, 600, 650]}


def instance(path, weight):
    font = instantiateVariableFont(TTFont(path), {"wght": weight}, overlap=OverlapMode.REMOVE)
    same_width = {}
    gsub = font["GSUB"].table
    for record in gsub.FeatureList.FeatureRecord:
        if record.FeatureTag == "tnum":
            for lookup in record.Feature.LookupListIndex:
                for table in gsub.LookupList.Lookup[lookup].SubTable:
                    same_width.update(getattr(table, "ExtSubTable", table).mapping)
    for table in font["cmap"].tables:
        if table.isUnicode():
            for code in range(ord("0"), ord("9") + 1):
                table.cmap[code] = same_width.get(table.cmap[code], table.cmap[code])
            table.cmap.setdefault(0xA0, table.cmap[0x20])  # A space that does not break.
            table.cmap.setdefault(0x2011, table.cmap[0x2D])  # A hyphen that does not.
    return font


def save(font, codes, out):
    options = Options()
    options.layout_features = []
    options.drop_tables += ["GSUB", "GPOS", "GDEF", "STAT", "DSIG", "gasp", "avar", "MVAR", "HVAR"]
    options.hinting = False
    options.name_IDs = [0, 1, 2, 3, 4, 5, 6, 13, 14]  # With the copyright and the license.
    subsetter = Subsetter(options)
    subsetter.populate(unicodes=codes or font.getBestCmap())
    subsetter.subset(font)
    font["head"].modified = font["head"].created  # The same file each time.
    font.recalcTimestamp = False
    font.save(out)


def main():
    source = pathlib.Path(sys.argv[1])
    to = pathlib.Path(__file__).parent.parent / "internal/render/fonts"
    for name, weights in WEIGHTS.items():
        for weight in weights:
            save(instance(source / f"{name}.ttf", weight), None, to / f"{name}-{weight}.ttf")
    # The digit that Routed Gothic takes from National Park (look.go).
    save(instance(source / "NationalPark.ttf", 400), [ord("1")], to / "NationalPark-400-one.ttf")
    shutil.copyfile(source / "routed-gothic.ttf", to / "routed-gothic.ttf")


main()
