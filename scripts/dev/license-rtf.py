#!/usr/bin/env python3
"""Regenerate the license section of deploy/desktop/windows/LICENSE.rtf from ./LICENSE.

The Windows installer's license page (the MSI wizard and the Burn bundle) renders this RTF, and
TestMSILicensePageCarriesOurLicenseText fails unless every sentence of ./LICENSE appears on it. So the
RTF is GENERATED, never hand-edited: run this after any change to LICENSE.

Everything above the "License" heading (what the installer installed, what setup does next) is kept as
written; everything from that heading down is replaced.

    python3 scripts/dev/license-rtf.py
"""
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
LICENSE = ROOT / "LICENSE"
RTF = ROOT / "deploy" / "desktop" / "windows" / "LICENSE.rtf"
HEADING = "{\\b\\fs19 License}\\par\n"
CANONICAL = "https://github.com/beardedparrott/Orchicon/blob/main/LICENSE"


def escape(line: str) -> str:
    # RTF control characters. The license is plain ASCII (the test's RTF reader does not decode \'xx
    # escapes), so these are the only characters needing care.
    return line.replace("\\", "\\\\").replace("{", "\\{").replace("}", "\\}")


def main() -> int:
    text = LICENSE.read_text(encoding="utf-8")
    if not text.isascii():
        bad = sorted({c for c in text if ord(c) > 127})
        print(f"LICENSE must be plain ASCII for the installer page; found {bad}", file=sys.stderr)
        return 1

    old = RTF.read_text(encoding="utf-8")
    cut = old.find(HEADING)
    if cut < 0:
        print("could not find the License heading in LICENSE.rtf", file=sys.stderr)
        return 1
    head = old[: cut + len(HEADING)]

    body = ["\\par\n"]
    for raw in text.rstrip("\n").split("\n"):
        line = raw.rstrip()
        body.append("\\par\n" if line == "" else escape(line) + "\\par\n")
    body.append("\\par\n")
    body.append("The authoritative copy is the LICENSE file in the Orchicon repository:\\par\n")
    body.append(CANONICAL + "\\par\n")
    body.append("}\n")

    new = head + "".join(body)
    # Collapse runs of blank paragraphs so the page is not a wall of white space.
    new = re.sub(r"(\\par\n){4,}", "\\\\par\n\\\\par\n", new)
    RTF.write_text(new, encoding="utf-8", newline="\n")
    print(f"wrote {RTF.relative_to(ROOT)} ({len(new)} bytes) from LICENSE")
    return 0


if __name__ == "__main__":
    sys.exit(main())
