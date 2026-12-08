#!/usr/bin/env python3
"""Package editors/vscode into a standard VS Code .vsix archive (zero npm/vsce needed)."""
import json
import os
import sys
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
EXT_DIR = ROOT / "editors" / "vscode"
OUT_DIR = ROOT / "bin"

CONTENT_TYPES_XML = """<?xml version="1.0" encoding="utf-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension=".json" ContentType="application/json"/>
  <Default Extension=".js" ContentType="application/javascript"/>
  <Default Extension=".md" ContentType="text/markdown"/>
  <Default Extension=".vsixmanifest" ContentType="text/xml"/>
</Types>
"""


def build_manifest(pkg: dict) -> str:
    publisher = pkg["publisher"]
    name = pkg["name"]
    version = pkg["version"]
    display = pkg.get("displayName", name)
    desc = pkg.get("description", "")
    return f"""<?xml version="1.0" encoding="utf-8"?>
<PackageManifest Version="2.0.0" xmlns="http://schemas.microsoft.com/developer/vsx-schema/2011" xmlns:d="http://schemas.microsoft.com/developer/vsx-schema-design/2011">
  <Metadata>
    <Identity Language="en-US" Id="{name}" Version="{version}" Publisher="{publisher}"/>
    <DisplayName>{display}</DisplayName>
    <Description xml:space="preserve">{desc}</Description>
    <Tags>aion,lsp,language</Tags>
    <Categories>Programming Languages</Categories>
  </Metadata>
  <Installation>
    <InstallationTarget Id="Microsoft.VisualStudio.Code"/>
  </Installation>
  <Dependencies/>
  <Assets>
    <Asset Type="Microsoft.VisualStudio.Code.Manifest" Path="extension/package.json" Addressable="true"/>
    <Asset Type="Microsoft.VisualStudio.Services.Content.Details" Path="extension/README.md" Addressable="true"/>
  </Assets>
</PackageManifest>
"""


def main() -> int:
    pkg = json.loads((EXT_DIR / "package.json").read_text(encoding="utf-8"))
    out_path = Path(sys.argv[1]) if len(sys.argv) > 1 else OUT_DIR / f"{pkg['name']}-{pkg['version']}.vsix"
    out_path.parent.mkdir(parents=True, exist_ok=True)

    with zipfile.ZipFile(out_path, "w", compression=zipfile.ZIP_DEFLATED) as zf:
        zf.writestr("[Content_Types].xml", CONTENT_TYPES_XML)
        zf.writestr("extension.vsixmanifest", build_manifest(pkg))
        for dirpath, _, filenames in os.walk(EXT_DIR):
            for fname in sorted(filenames):
                if fname.endswith(".vsix") or fname.startswith("."):
                    continue
                full = Path(dirpath) / fname
                rel = full.relative_to(EXT_DIR).as_posix()
                zf.write(full, f"extension/{rel}")

    print(f"Packaged {out_path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
