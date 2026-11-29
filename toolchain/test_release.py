#!/usr/bin/env python3
"""Exercise a release archive as an offline consumer with only Go, Python and Git."""

import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile

import install


def check(path, *args, env=None, status=0):
    result = subprocess.run(args, cwd=path, env=env, text=True, capture_output=True, timeout=300)
    if result.returncode != status:
        raise ValueError(
            f"{args[0]} {args[1:]}: status {result.returncode}\n{result.stdout}\n{result.stderr}"
        )
    return result.stdout


def policy_change(archive, release_dir, tag, platform):
    """Publish a fixture with the same executable and one baseline exclusion."""
    dest = release_dir / tag
    dest.mkdir()
    output = dest / f"{tag}-{platform}.tar.gz"
    with (
        tarfile.open(archive, "r:gz") as source,
        tarfile.open(output, "w:gz", compresslevel=1) as target,
    ):
        for member in source:
            with source.extractfile(member) as data:
                if member.name == "baseline.json":
                    baseline = json.load(data)
                    baseline["linters"].setdefault("exclusions", {}).setdefault("rules", []).append(
                        {"path": "nested.go", "linters": ["gocritic"]}
                    )
                    encoded = json.dumps(baseline).encode()
                    member.size = len(encoded)
                    target.addfile(member, io.BytesIO(encoded))
                else:
                    target.addfile(member, data)
    checksum = hashlib.sha256(output.read_bytes()).hexdigest()
    manifest = dest / "manifest.json"
    manifest.write_text(json.dumps({"version": tag, "assets": {output.name: checksum}}))
    return {"version": tag, "manifest_sha256": hashlib.sha256(manifest.read_bytes()).hexdigest()}


def exercise(archive, temp):
    tag, goos, arch = archive.name.removesuffix(".tar.gz").rsplit("-", 2)
    root = temp / "project"
    root.mkdir()
    check(root, "git", "init", "-q")
    (root / "go.mod").write_text("module example.com/consumer\n\ngo 1.26\n")
    source = """package consumer

import (
    "errors"
    "strconv"
)

func Number(s string) error {
    if _, err := strconv.Atoi(s); err != nil {
        return errors.New("failed to parse input")
    }
    return nil
}
"""
    (root / "consumer.go").write_text(source)
    check(root, "gofmt", "-w", "consumer.go")
    original_mod = (root / "go.mod").read_bytes()
    release = temp / "releases" / tag
    release.mkdir(parents=True)
    (release / archive.name).symlink_to(archive)
    checksum = hashlib.sha256(archive.read_bytes()).hexdigest()
    manifest = {"version": tag, "revision": "fixture", "assets": {archive.name: checksum}}
    manifest_path = release / "manifest.json"
    manifest_path.write_text(json.dumps(manifest))
    pin = {"version": tag, "manifest_sha256": "0" * 64}
    pin_path = root / ".lint-toolchain.lock.json"
    pin_path.write_text(json.dumps(pin))
    install.BASE = release.parent.as_uri()
    os.environ["XDG_CACHE_HOME"] = str(temp / "cache")
    try:
        with install.selected(root):
            raise AssertionError("corrupt manifest digest was accepted")
    except ValueError as exc:
        if "checksum mismatch" not in str(exc):
            raise

    def write_manifest(assets):
        manifest["assets"] = assets
        manifest_path.write_text(json.dumps(manifest))
        pin["manifest_sha256"] = hashlib.sha256(manifest_path.read_bytes()).hexdigest()
        pin_path.write_text(json.dumps(pin))

    for assets, expected in [
        ({}, "no verified asset"),
        ({archive.name: "0" * 64}, "checksum mismatch"),
    ]:
        write_manifest(assets)
        try:
            with install.selected(root):
                raise AssertionError("invalid platform asset was accepted")
        except ValueError as exc:
            if expected not in str(exc):
                raise
    write_manifest({archive.name: checksum})
    with install.selected(root) as bundle:
        env = dict(
            os.environ,
            GOWORK="off",
            GOPROXY="off",
            GOMODCACHE=str(temp / "empty-mod-cache"),
            GOLANGCI_LINT_CACHE=str(temp / "lint-cache"),
        )
        launcher = str(bundle / "run.py")
        report = root / "results.json"
        check(
            root,
            sys.executable,
            launcher,
            "run",
            "--output.json.path",
            str(report),
            "./...",
            env=env,
            status=1,
        )
        findings = json.loads(report.read_text())["Issues"]
        for name, text in [("stmtlint", "headerinit:"), ("gocritic", "ruleguard:")]:
            if not any(i["FromLinter"] == name and text in i["Text"] for i in findings):
                raise AssertionError(f"{name} missing from {findings}")
        overlay = {
            "config": {
                "linters": {
                    "exclusions": {"rules": [{"path": "consumer.go", "linters": ["stmtlint"]}]}
                }
            }
        }
        (root / ".lint-overlay.json").write_text(json.dumps(overlay))
        check(
            root,
            sys.executable,
            launcher,
            "run",
            "--output.json.path",
            str(report),
            "./...",
            env=env,
            status=1,
        )
        findings = json.loads(report.read_text())["Issues"]
        if any(i["FromLinter"] == "stmtlint" for i in findings) or not any(
            i["FromLinter"] == "gocritic" for i in findings
        ):
            raise AssertionError("overlay exclusions changed the wrong findings")
        nested = root / "nested"
        nested.mkdir()
        (nested / "go.mod").write_text("module example.com/nested\n\ngo 1.26\n")
        (nested / "nested.go").write_bytes((root / "consumer.go").read_bytes())
        check(
            nested,
            sys.executable,
            launcher,
            "run",
            "--config=" + str(root / ".lint-overlay.json"),
            "--output.json.path",
            str(report),
            "./...",
            env=env,
            status=1,
        )
        findings = json.loads(report.read_text())["Issues"]
        for linter in ("stmtlint", "gocritic"):
            if not any(
                i["FromLinter"] == linter and i["Pos"]["Filename"].endswith("nested.go")
                for i in findings
            ):
                raise AssertionError(f"nested module lost {linter} findings")
        check(root, sys.executable, launcher, "stmtlint", "-fix", "./...", env=env, status=0)
        if "if _, err :=" in (root / "consumer.go").read_text():
            raise AssertionError("standalone fixer left the if header intact")
        check(root, "go", "test", "./...", env=env)
        if (root / "go.mod").read_bytes() != original_mod or (root / "go.sum").exists():
            raise AssertionError("lint modified consumer module dependencies")
    manifest_path.unlink()
    with install.selected(root) as cached:
        check(root, str(cached / "golangci-lint"), "version")
    next_tag = "toolchain-v0.0.1" if tag != "toolchain-v0.0.1" else "toolchain-v0.0.2"
    next_pin = policy_change(archive, release.parent, next_tag, f"{goos}-{arch}")
    pin_path.write_text(json.dumps(next_pin))
    with install.selected(root) as updated:
        check(
            nested,
            sys.executable,
            str(updated / "run.py"),
            "run",
            "--output.json.path",
            str(report),
            "./...",
            env=env,
            status=1,
        )
    findings = json.loads(report.read_text())["Issues"]
    linters = {finding["FromLinter"] for finding in findings}
    if "gocritic" in linters or "stmtlint" not in linters:
        raise AssertionError("changing the release pin did not apply the new baseline")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp:
        exercise(Path(sys.argv[1]).resolve(), Path(tmp))
