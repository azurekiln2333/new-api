"""Generate the homepage title subset of Noto Serif SC (weight 900).

The homepage renders CJK only through .kiln-title:lang(zh|ja), which uses
--kiln-serif at font-weight 900. Every other homepage rule uses the Latin
--kiln-latin / --kiln-mono stacks, so a full CJK webfont (1.4 MB per weight,
~6 MB for the variable package) is unnecessary. This script subsets the
static Noto Serif SC chinese-simplified-900 face to the glyphs the two title
keys actually use in every shipped locale, plus printable ASCII and the
typographic punctuation the page uses.

Run from the repository root:
    python web/scripts/build-home-title-font.py

Requires fonttools + brotli (pip install fonttools brotli) and the
@fontsource/noto-serif-sc package (any install, e.g. `npx --package
@fontsource/noto-serif-sc` or a temporary `bun add`); it is not a build
dependency because the package unpacks ~86 MB of CJK faces while only a
24 KB subset is committed. Pass the package directory as the first argument,
or set NOTO_SERIF_SC_DIR.

The static chinese-simplified face lacks a few traditional/Japanese variants
(e.g. U+7AAF, U+62E1); those fall back to the OS serif stack, matching the
previous Google Fonts behaviour (it also served only Noto Serif SC).
"""
import json
import os
import sys

from fontTools import subset

WEB = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SOURCE = os.path.join(
    sys.argv[1]
    if len(sys.argv) > 1
    else os.environ.get("NOTO_SERIF_SC_DIR")
    or os.path.join(WEB, "node_modules/@fontsource/noto-serif-sc"),
    "files/noto-serif-sc-chinese-simplified-900-normal.woff2",
)
OUTPUT = os.path.join(WEB, "src/assets/fonts/kiln-title-serif-900.woff2")
LOCALES = ("en", "zh", "zh-TW", "fr", "ja", "ru", "vi")
TITLE_KEYS = (
    "Route intelligence through the kiln.",
    "Forge every request with intent.",
)


def main() -> int:
    if not os.path.exists(SOURCE):
        print(
            f"missing source font: {SOURCE}\n"
            "install @fontsource/noto-serif-sc (e.g. `bun add -d` in web/, "
            "run this script, then remove the dependency) or pass its "
            "package directory as the first argument.",
            file=sys.stderr,
        )
        return 1

    chars = {chr(code) for code in range(0x20, 0x7F)}
    chars.update("\u2014\u2026\u00b7\u00b0\u2103\u2019\u201c\u201d\u00e9\u00e8\u00e0\u00fc\u00f6\u00e7\u00f1\u00df")
    chars.update("\u3001\u3002\uff0c\uff1b\uff1a\uff01\uff1f\u300a\u300b\u300c\u300d\uff08\uff09")
    for locale in LOCALES:
        path = os.path.join(WEB, f"src/i18n/locales/{locale}.json")
        with open(path, encoding="utf-8") as handle:
            translation = json.load(handle)["translation"]
        for key in TITLE_KEYS:
            chars.update(translation.get(key, ""))

    options = subset.Options()
    options.flavor = "woff2"
    options.layout_features = ["*"]
    options.name_IDs = ["*"]
    options.name_languages = ["*"]
    font = subset.load_font(SOURCE, options)
    subsetter = subset.Subsetter(options=options)
    subsetter.populate(text="".join(sorted(chars)))
    subsetter.subset(font)

    # Noto declares no Reserved Font Name, so the subset keeps the family
    # name and the CSS stack resolves it as before.
    os.makedirs(os.path.dirname(OUTPUT), exist_ok=True)
    subset.save_font(font, OUTPUT, options)
    print(
        f"glyph chars={len(chars)} cjk={sum(1 for c in chars if ord(c) > 0x2E7F)} "
        f"bytes={os.path.getsize(OUTPUT)}"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
