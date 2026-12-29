"""Checks that every text of both windows has a Persian translation."""
import json
import pathlib
import re
import sys

root = pathlib.Path(__file__).parent.parent / "gui"
fa = json.loads((root / "openinit_gui/fa.json").read_text(encoding="utf-8"))
used = set()
for f in [*(root / "openinit_gui").glob("*.py"), root / "web/app.js"]:
    text = f.read_text(encoding="utf-8")
    used |= set(re.findall(r'\b_\(\s*"((?:[^"\\]|\\.)*)"', text)) | set(re.findall(r"\b_\('([^']*)'", text))
    # Tables that are translated where they are shown.
    for table in re.findall(r"(?:ERRORS|STEPS) = \{(.*?)\n\}", text, re.S):
        used |= set(re.findall(r':\s*"([^"]+)"', table))
missing = sorted(used - set(fa) - {""})
broken = sorted(k for k, v in fa.items() if k.count("{}") != v.count("{}"))
for t in missing:
    print("::error::not translated:", t)
for t in broken:
    print("::error::placeholders differ:", t)
print(len(used), "texts,", len(missing), "missing,", len(broken), "broken; unused:", sorted(set(fa) - used)[:20])
sys.exit(bool(missing or broken))
