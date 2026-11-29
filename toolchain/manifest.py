#!/usr/bin/env python3
"""Write the release manifest and the pin consumers can copy into their checkout."""

import hashlib
import json
from pathlib import Path
import subprocess
import sys

from install import TAG


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as data:
        for block in iter(lambda: data.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def module_replacements(module):
    raw = subprocess.check_output(["go", "mod", "edit", "-json", module], timeout=30)
    return {entry["Old"]["Path"]: entry["New"] for entry in json.loads(raw)["Replace"]}


def build_sources():
    main = module_replacements("go.mod")
    plugin = module_replacements("toolchain/stmtlint/go.mod")
    tools = "golang.org/x/tools"
    critic = "github.com/go-critic/go-critic"
    if main[tools] != plugin[tools]:
        raise ValueError("the plugin and linter require different x/tools replacements")
    for module in (tools, critic):
        if not main[module].get("Version"):
            raise ValueError(f"{module} requires a versioned replacement")
    tree = subprocess.check_output(
        ["git", "rev-parse", "HEAD:toolchain/stmtlint"], text=True, timeout=10
    ).strip()
    return {"stmtlint_tree": tree, "x_tools": main[tools], "go_critic": main[critic]}


def main(tag, dist):
    if not TAG.fullmatch(tag):
        raise ValueError("invalid toolchain release tag")
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True, timeout=10).strip()
    assets = {f"{tag}-{p}.tar.gz" for p in ("darwin-arm64", "linux-amd64", "linux-arm64")}
    if {p.name for p in dist.iterdir()} != assets:
        raise ValueError(f"platform archives must match {sorted(assets)}")
    checksums = {name: sha256(dist / name) for name in sorted(assets)}
    manifest = {
        "version": tag,
        "revision": revision,
        "sources": build_sources(),
        "assets": checksums,
    }
    path = dist / "manifest.json"
    path.write_text(json.dumps(manifest, sort_keys=True, indent=2) + "\n")
    pin = {"version": tag, "manifest_sha256": sha256(path)}
    notes = f"Native lint bundles built from `{revision}`.\n\nConsumer pin for `.lint-toolchain.lock.json`\n\n"
    Path("dist-release-notes.md").write_text(
        notes + "\x60\x60\x60json\n" + json.dumps(pin, indent=2) + "\n\x60\x60\x60\n"
    )


if __name__ == "__main__":
    main(sys.argv[1], Path(sys.argv[2]))
