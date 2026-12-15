#!/usr/bin/env python3
"""Generate a reproducible CycloneDX 1.5 SBOM for SpellboundOS (Go ARM64 + Android Companion)."""
import json
import re
from pathlib import Path


def parse_go_mod(go_mod_path: Path) -> list[dict]:
    components = []
    in_require = False
    for raw in go_mod_path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if line.startswith("require ("):
            in_require = True
            continue
        if in_require and line == ")":
            in_require = False
            continue
        if line.startswith("require ") and not line.endswith("("):
            line = line[len("require "):].strip()
        elif not in_require:
            continue
        if not line or line.startswith("//"):
            continue
        indirect = "// indirect" in line
        code = line.split("//", 1)[0].strip()
        parts = code.split()
        if len(parts) < 2:
            continue
        name, ver = parts[0], parts[1]
        components.append({
            "type": "library",
            "name": name,
            "version": ver,
            "purl": f"pkg:golang/{name}@{ver}",
            "scope": "optional" if indirect else "required",
        })
    components.sort(key=lambda c: (c["name"], c["version"]))
    return components


def main() -> int:
    repo = Path(__file__).resolve().parents[1]
    go_mod = repo / "pixel-watch3" / "go.mod"
    manifest = repo / "android" / "SpellboundFit" / "app" / "src" / "main" / "AndroidManifest.xml"
    manifest_text = manifest.read_text(encoding="utf-8")
    perms = sorted(set(re.findall(r'android:name="(android\.permission\.[^"]+)"', manifest_text)))

    sbom = {
        "bomFormat": "CycloneDX",
        "specVersion": "1.5",
        "version": 1,
        "metadata": {
            "component": {
                "type": "operating-system",
                "name": "SpellboundOS",
                "version": "0.3.0-m12",
                "licenses": [{"license": {"id": "MIT"}}],
                "properties": [
                    {"name": "target_hardware", "value": "Google Pixel Watch 3 (SW5100 / sol)"},
                    {"name": "google_play_services", "value": "none"},
                    {"name": "firebase", "value": "none"},
                    {"name": "watch_direct_internet_production", "value": "disabled"},
                    {"name": "android_companion_permissions", "value": ",".join(perms)},
                ],
            }
        },
        "components": parse_go_mod(go_mod) + [
            {
                # Embedded with go:embed (pixel-watch3/fonts/); subset to the glyphs the UI uses.
                "type": "data",
                "name": "Inter (subset: Regular, Medium, SemiBold, Bold)",
                "version": "4.0",
                "licenses": [{"license": {"id": "OFL-1.1"}}],
                "scope": "required",
            },
            {
                # fonts/emoji.pack, made by tools/build_emoji.py from the system font.
                "type": "data",
                "name": "Noto Color Emoji (scaled bitmaps)",
                "version": "2.057",
                "licenses": [{"license": {"id": "OFL-1.1"}}],
                "scope": "required",
            },
        ],
    }

    out = repo / "docs" / "SBOM.json"
    out.write_text(json.dumps(sbom, indent=2) + "\n", encoding="utf-8")
    print(f"Wrote {out} ({len(sbom['components']) - 2} pinned Go modules plus the embedded Inter and emoji fonts, zero Play Services)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
