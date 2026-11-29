#!/usr/bin/env python3
"""Exercise a release archive as an offline consumer with only Go, Python and Git."""

import hashlib
import io
import json
import os
from pathlib import Path
import re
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


def marked_diagnostics(root, launcher, env):
    project = root / "fixture"
    project.mkdir()
    (project / "go.mod").write_text("module example.com/fixture\n\ngo 1.26\n")
    source = (Path(__file__).parent / "testdata/diagnostics.go").read_text()
    (project / "fixture.go").write_text(source)
    expected = {"F": set(), "S": set()}
    for line, text in enumerate(source.splitlines(), start=1):
        marks = re.search(r"// ([FS](?: [FS])*)$", text)
        if marks:
            for mark in marks[1].split():
                expected[mark].add(line)
    report = project / "report.json"
    check(
        project,
        sys.executable,
        launcher,
        "run",
        "--output.json.path",
        str(report),
        "./...",
        env=env,
        status=1,
    )
    issues = json.loads(report.read_text())["Issues"]
    for mark, linter in (("F", "gocritic"), ("S", "stmtlint")):
        actual = {
            issue["Pos"]["Line"]
            for issue in issues
            if issue["FromLinter"] == linter
            and (linter != "gocritic" or "ruleguard:" in issue["Text"])
        }
        if not expected[mark] or actual != expected[mark]:
            raise AssertionError(
                f"{linter}: expected {sorted(expected[mark])}, got {sorted(actual)}"
            )


def rule_overrides(root, launcher, env):
    path = root / ".lint-overlay.json"
    options = {"name": "early-return", "severity": "warning"}
    config = {"linters": {"default": "all", "settings": {"revive": {"rules": [options]}}}}
    path.write_text(json.dumps({"config": config}))
    cmd = [sys.executable, launcher, "effective-config"]
    merged = json.loads(check(root, *cmd, env=env))["linters"]
    rules = [
        rule for rule in merged["settings"]["revive"]["rules"] if rule["name"] == "early-return"
    ]
    if merged["default"] != "all" or rules != [options]:
        raise AssertionError("stricter baseline settings were lost")
    listing = json.loads(check(root, sys.executable, launcher, "linters", "--json", env=env))
    enabled = {linter["name"] for linter in listing["Enabled"]}
    if not {"asciicheck", "stmtlint", "gocritic"} <= enabled:
        raise AssertionError("golangci-lint did not enable the requested linters")
    options["disabled"] = True
    path.write_text(json.dumps({"config": config}))
    rejected = subprocess.run(cmd, cwd=root, env=env, text=True, capture_output=True, timeout=30)
    if rejected.returncode == 0 or "required revive rule disabled" not in rejected.stderr:
        raise AssertionError("a duplicate rule weakened the release baseline")
    path.unlink()


def context_suggestions(root, launcher, env):
    module = root / "logscope"
    module.mkdir()
    (module / "go.mod").write_text("module example.com/logscope\n\ngo 1.26\n")
    fixture = Path(__file__).parent / "testdata/logscope/scope.go"
    target = module / "scope.go"
    target.write_bytes(fixture.read_bytes())
    report = module / "issues.json"
    check(module, "go", "test", ".", env=env)
    check(module, sys.executable, launcher, "run", "--enable-only=sloglint", "--fix",
          "--output.json.path", str(report), ".", env=env, status=1)
    check(module, "go", "test", ".", env=env)
    fixed = target.read_text()
    for call in ('WarnContext(ctx, "named")', 'WarnContext(req.Context(), "named request")'):
        if call not in fixed:
            raise AssertionError(f"missing applicable context fix {call}")
    remaining = json.loads(report.read_text())["Issues"]
    contexts = [issue for issue in remaining if issue["Text"] == "WarnContext should be used instead"]
    if len(contexts) != 4:
        raise AssertionError(f"expected four context findings for manual fixes: {remaining}")


def check_build_targets(root, env):
    module = root / "targets"
    module.mkdir()
    (module / "go.mod").write_text("module example.com/targets\n\ngo 1.26\n")
    targets = (("linux", "arm64"), ("linux", "amd64"), ("windows", "amd64"))
    source = """package main

func main() {
	values := map[int]int{}
	if value, ok := values[0]; ok {
		println(value)
	}
}
"""
    for goos, arch in targets:
        (module / f"main_{goos}_{arch}.go").write_text(source)
    report = module / "issues.json"
    for goos, arch in targets:
        target_env = dict(env, GOOS=goos, GOARCH=arch, CGO_ENABLED="0")
        check(
            module,
            sys.executable,
            str(Path(install.__file__).resolve()),
            "run",
            "--enable-only=stmtlint",
            "--output.json.path",
            str(report),
            ".",
            env=target_env,
            status=1,
        )
        issues = json.loads(report.read_text())["Issues"]
        flagged = {Path(issue["Pos"]["Filename"]).name for issue in issues}
        linters = {issue["FromLinter"] for issue in issues}
        if flagged != {f"main_{goos}_{arch}.go"} or linters != {"stmtlint"}:
            raise AssertionError(f"{goos}/{arch} selected unexpected findings: {issues}")
        executable = module / "target.bin"
        check(module, "go", "build", "-o", str(executable), ".", env=target_env)
        info = check(module, "go", "version", "-m", str(executable), env=env)
        if f"GOOS={goos}" not in info or f"GOARCH={arch}" not in info:
            raise AssertionError(f"build has the wrong target: {info}")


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
        go_bin = Path(check(root, "go", "env", "GOROOT").strip()) / "bin"
        env = dict(
            os.environ,
            PATH=str(go_bin) + os.pathsep + os.environ["PATH"],
            GOWORK="off",
            GOPROXY="off",
            GOMODCACHE=str(temp / "empty-mod-cache"),
            GOCACHE=str(temp / "go-build-cache"),
            GOLANGCI_LINT_CACHE=str(temp / "lint-cache"),
        )
        settings = json.loads(check(root, "go", "env", "-json", "GOMODCACHE", "GOPROXY", env=env))
        if settings != {key: env[key] for key in settings}:
            raise AssertionError("Go did not select the offline consumer environment")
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
        marked_diagnostics(root, launcher, env)
        context_suggestions(root, launcher, env)
        rule_overrides(root, launcher, env)
        check_build_targets(root, env)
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
        bindings = Path(__file__).resolve().parent / "testdata" / "bindings" / "bindings_test.go"
        (root / "bindings_test.go").write_bytes(bindings.read_bytes())
        check(root, "go", "test", "-count=1", "-run", "^TestIndependentBindings$", ".", env=env)
        check(root, sys.executable, launcher, "stmtlint", "-fix", "./...", env=env, status=0)
        check(root, "go", "test", "-count=1", "-run", "^TestIndependentBindings$", ".", env=env)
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
