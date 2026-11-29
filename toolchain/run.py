#!/usr/bin/env python3
"""Run the bundled linter with the release baseline and the checkout's overlay."""

import copy
from contextlib import contextmanager
import fcntl
import json
import os
from pathlib import Path
import subprocess
import sys

HERE = Path(__file__).resolve().parent
STANDARD = {"errcheck", "govet", "ineffassign", "staticcheck", "unused"}
STRICTER = {
    ("linters", "settings", "sloglint", "context"): ["scope", "all"],
    ("linters", "settings", "sloglint", "no-global"): ["default", "all"],
}
RULES = ("linters", "settings", "gocritic", "settings", "ruleguard", "rules")


def extend(base, change, path=()):
    if isinstance(base, dict) and isinstance(change, dict):
        result = copy.deepcopy(base)
        for key, value in change.items():
            result[key] = extend(base[key], value, (*path, key)) if key in base else value
        return result
    if path == ("linters", "settings", "custom", "stmtlint", "settings", "disable") and change:
        raise ValueError("stmtlint rules are required by the baseline")
    if isinstance(base, list) and isinstance(change, list):
        result = list(base)
        if path == ("linters", "settings", "revive", "rules"):
            by_name = {rule["name"]: index for index, rule in enumerate(base)}
            for rule in change:
                if not isinstance(rule, dict) or not isinstance(rule.get("name"), str):
                    raise ValueError("revive rules require a name")
                name = rule["name"]
                if name not in by_name:
                    by_name[name] = len(result)
                    result.append(rule)
                    continue
                if rule.get("disabled"):
                    raise ValueError(f"required revive rule disabled: {name}")
                index = by_name[name]
                result[index] = extend(result[index], rule, (*path, name))
            return result
        for value in change:
            if value not in result:
                result.append(value)
        return result
    if path == RULES and isinstance(change, str):
        return ",".join(dict.fromkeys([*base.split(","), *change.split(",")]))
    if base == change and type(base) is type(change):
        return base
    order = STRICTER.get(path, [])
    if base in order and change in order and order.index(change) >= order.index(base):
        return change
    raise ValueError(f'overlay conflicts with required setting {".".join(path)}')


def compose(root):
    baseline = json.loads((HERE / "baseline.json").read_text())
    overlay_path = root / ".lint-overlay.json"
    overlay = json.loads(overlay_path.read_text()) if overlay_path.exists() else {}
    if not isinstance(overlay, dict) or set(overlay) - {"config", "substitutes"}:
        raise ValueError(f"{overlay_path} expects config and optional substitutes")
    config = overlay.get("config", {})
    subs = overlay.get("substitutes", {})
    if not isinstance(config, dict) or not isinstance(subs, dict):
        raise ValueError(f"{overlay_path} requires objects for config and substitutes")
    required = set(baseline["linters"]["enable"])
    if baseline["linters"].get("default", "standard") == "standard":
        required.update(STANDARD)
    for name, reason in subs.items():
        if name not in required or not isinstance(reason, dict) or set(reason) != {"run", "why"}:
            raise ValueError(f"invalid substitute for {name}")
        if not all(isinstance(v, str) and v.strip() for v in reason.values()):
            raise ValueError(f"{name} requires a replacement command and reason")
    selection = config.get("linters", {})
    if not isinstance(selection, dict):
        raise ValueError("linters must be an object")
    explicit_substitutes = set(selection.get("enable", [])) & subs.keys()
    if explicit_substitutes:
        raise ValueError(f'linters both enabled and substituted: {", ".join(sorted(explicit_substitutes))}')
    default = selection.get("default")
    if default in ("all", "fast", "none"):
        # Keep baseline linters when the consumer chooses a different default group.
        baseline["linters"]["default"] = default
        baseline["linters"]["enable"] = sorted(required)
    result = extend(baseline, config)
    linters = result["linters"]
    disabled = set(linters.get("disable", []))
    missing = (required & disabled) - subs.keys()
    if missing:
        raise ValueError(f'required linters disabled: {", ".join(sorted(missing))}')
    if subs:
        linters["enable"] = [name for name in linters["enable"] if name not in subs]
        linters["disable"] = sorted(disabled | subs.keys())
    rules = linters["settings"]["gocritic"]["settings"]["ruleguard"]
    rules["rules"] = rules["rules"].replace("${bundle}/", str(HERE) + "/")
    return result


def compose_args(root, args):
    """A matrix driver can pass the checkout overlay explicitly from a nested module."""
    remaining = []
    flags = iter(args)
    for arg in flags:
        if arg == "--":
            remaining.extend([arg, *flags])
            break
        if arg == "--no-config" or arg.startswith("--no-config="):
            raise ValueError("the released baseline requires a configuration")
        if arg in ("-c", "--config"):
            value = next(flags, "")
        elif arg.startswith("--config="):
            value = arg.partition("=")[2]
        elif arg.startswith("-c") and not arg.startswith("--"):
            value = arg[2:].removeprefix("=")
        else:
            remaining.append(arg)
            continue
        if not value or Path(value).resolve() != (root / ".lint-overlay.json").resolve():
            raise ValueError("pass the checkout .lint-overlay.json as the explicit configuration")
    return remaining


@contextmanager
def effective_file(root, config):
    """Keep one generated config per worktree. Concurrent readers can share it."""
    name = ".lint-toolchain.generated.json"
    path = root / name
    gitdir = subprocess.check_output(
        ["git", "rev-parse", "--absolute-git-dir"], cwd=root, text=True, timeout=10
    ).strip()
    desired = (json.dumps(config, indent=2) + "\n").encode()
    with (Path(gitdir) / "lint-toolchain-config.lock").open("a") as lock:
        while True:
            fcntl.flock(lock, fcntl.LOCK_SH)
            if path.is_symlink():
                raise ValueError(f"{path} must be a regular generated file")
            if path.is_file() and path.read_bytes() == desired:
                yield path
                return
            fcntl.flock(lock, fcntl.LOCK_EX)
            if not path.is_file() or path.read_bytes() != desired:
                staging = root / (name + ".tmp")
                tracked = subprocess.check_output(
                    ["git", "ls-files", "--", name, staging.name], cwd=root, timeout=10
                )
                if tracked:
                    raise ValueError(f"{name} and its staging file must be untracked")
                staging.unlink(missing_ok=True)
                with staging.open("xb") as target:
                    target.write(desired)
                os.replace(staging, path)
            # A downgrade can briefly release the lock. Recheck under the shared
            # lease before handing this process its path.
            fcntl.flock(lock, fcntl.LOCK_UN)


def run(root, args):
    if args[:1] == ["stmtlint"]:
        os.execv(HERE / "stmtlint", [str(HERE / "stmtlint"), *args[1:]])
    if args[:1] == ["effective-config"]:
        print(json.dumps(compose(root), indent=2))
        return 0
    uses_config = args[:1] in (["run"], ["fmt"], ["linters"], ["formatters"], ["config"])
    if not uses_config:
        os.execv(HERE / "golangci-lint", [str(HERE / "golangci-lint"), *args])
    args = compose_args(root, args)
    with effective_file(root, compose(root)) as config:
        cmd = [str(HERE / "golangci-lint"), args[0], "--config", str(config), *args[1:]]
        return subprocess.run(cmd).returncode


if __name__ == "__main__":
    try:
        repo = subprocess.check_output(
            ["git", "rev-parse", "--show-toplevel"], text=True, timeout=10
        ).strip()
        sys.exit(run(Path(repo), sys.argv[1:]))
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        sys.exit(f"lint toolchain: {exc}")
