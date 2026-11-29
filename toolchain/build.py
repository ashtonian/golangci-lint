#!/usr/bin/env python3
"""Build both native commands against the same workspace and package the release."""

import argparse
import gzip
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
PLUGIN = "github.com/ashtonian/golangci-lint/toolchain/stmtlint"


def output(*args, cwd=ROOT):
    return subprocess.check_output(args, cwd=cwd, text=True, timeout=60).strip()


def verify_build(path, goos, arch):
    rows = output("go", "version", "-m", str(path)).splitlines()[1:]
    records = [row.strip().split("\t") for row in rows]
    modules = {row[1] for row in records if row[0] in ("dep", "mod")}
    if PLUGIN not in modules:
        raise ValueError(f"{path.name} omits the expected stmtlint module")
    for row in records:
        if row[0] == "=>" and (len(row) < 3 or not row[2].startswith("v")):
            raise ValueError(f"{path.name} contains an unversioned module replacement")
    settings = {row[1] for row in records if row[0] == "build"}
    if not {f"GOOS={goos}", f"GOARCH={arch}", "CGO_ENABLED=1", "-trimpath=true"} <= settings:
        raise ValueError(f"{path.name} has unexpected build settings")
    for index, row in enumerate(records[:-1]):
        if row[:2] == ["dep", "golang.org/x/tools"] and records[index + 1][0] == "=>":
            return records[index + 1][1:3]
    raise ValueError(f"{path.name} omits the x/tools replacement")


def archive(directory, dest, epoch):
    with (
        dest.open("wb") as raw,
        gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=epoch) as gz,
    ):
        with tarfile.open(mode="w", fileobj=gz, format=tarfile.USTAR_FORMAT) as tar:
            for path in sorted(directory.iterdir()):
                info = tarfile.TarInfo(path.name)
                info.mode = 0o755 if path.name in ("golangci-lint", "stmtlint", "run.py") else 0o644
                info.mtime = epoch
                info.size = path.stat().st_size
                with path.open("rb") as f:
                    tar.addfile(info, f)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--tag", required=True)
    p.add_argument("--out", type=Path, required=True)
    args = p.parse_args()
    if not re.fullmatch(r"toolchain-v[0-9]+\.[0-9]+\.[0-9]+", args.tag):
        p.error("use a toolchain-vMAJOR.MINOR.PATCH tag")
    revision = output("git", "rev-parse", "HEAD")
    epoch = int(output("git", "show", "-s", "--format=%ct", revision))
    build_date = output("git", "show", "-s", "--format=%cI", revision)
    host_os = output("go", "env", "GOHOSTOS")
    host_arch = output("go", "env", "GOHOSTARCH")
    args.out.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as tmp:
        temp = Path(tmp)
        stage = temp / "stage"
        stage.mkdir()
        work = temp / "go.work"
        env = dict(os.environ, GOWORK=str(work), GOOS=host_os, GOARCH=host_arch, CGO_ENABLED="1")
        subprocess.run(
            ["go", "work", "init", str(ROOT), str(HERE / "stmtlint")],
            cwd=temp,
            env=env,
            check=True,
            timeout=30,
        )
        imports = temp / "plugins.go"
        imports.write_text(f'package main\n\nimport _ "{PLUGIN}/golangci"\n')
        compiled = temp / "compiled.go"
        subprocess.run(
            ["go", "run", "./toolchain/cmd/precompile", str(HERE / "rules.go"), str(compiled)],
            cwd=ROOT,
            env=env,
            check=True,
            timeout=300,
        )
        overlay = temp / "overlay.json"
        overlay.write_text(
            json.dumps(
                {
                    "Replace": {
                        str(ROOT / "cmd/golangci-lint/plugins.go"): str(imports),
                        str(ROOT / "pkg/golinters/gocritic/bundle.go"): str(compiled),
                    }
                }
            )
        )
        flags = (
            f"-s -w -X main.version={args.tag} -X main.commit={revision} -X main.date={build_date}"
        )
        build = ["go", "build", "-trimpath", "-buildvcs=false"]
        subprocess.run(
            [
                *build,
                "-overlay",
                str(overlay),
                "-ldflags",
                flags,
                "-o",
                str(stage / "golangci-lint"),
                "./cmd/golangci-lint",
            ],
            cwd=ROOT,
            env=env,
            check=True,
            timeout=1800,
        )
        subprocess.run(
            [*build, "-ldflags", "-s -w", "-o", str(stage / "stmtlint"), "./cmd/stmtlint"],
            cwd=HERE / "stmtlint",
            env=env,
            check=True,
            timeout=600,
        )
        lint_tools = verify_build(stage / "golangci-lint", host_os, host_arch)
        fixer_tools = verify_build(stage / "stmtlint", host_os, host_arch)
        if lint_tools != fixer_tools:
            raise ValueError("the linter and fixer contain different x/tools revisions")
        for name in ("baseline.json", "rules.go", "run.py"):
            shutil.copyfile(HERE / name, stage / name)
        shutil.copyfile(ROOT / "LICENSE", stage / "LICENSE")
        dest = args.out / f"{args.tag}-{host_os}-{host_arch}.tar.gz"
        archive(stage, dest, epoch)
        print(dest)


if __name__ == "__main__":
    main()
