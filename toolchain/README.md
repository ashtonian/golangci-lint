# Go lint toolchain

## Overview

Each release packages two native commands, the baseline configuration, and the ruleguard source. The golangci-lint executable includes the stmtlint module plugin. The standalone stmtlint command applies its suggested fixes. Run the test suite after applying fixes. The release checks variables whose addresses escape and log calls with blank or shadowed context parameters. Those log calls keep their diagnostics for manual correction. The same release supports local make targets and the public GitHub Action on Linux amd64, Linux arm64 (including 64-bit Raspberry Pi OS), and macOS arm64.

## Configuration

| Input | Type | Default | Meaning |
|---|---|---|---|
| `.lint-toolchain.lock.json` | JSON object | Required | Copy the release's `version` and `manifest_sha256` into the root of the checkout. |
| `.lint-overlay.json` | JSON object | `{}` | Repository-specific golangci options under `config` and explicit linter substitutions under `substitutes`. |
| `XDG_CACHE_HOME` | Directory | `~/.cache` | Verified bundles live under `golangci-toolchain/<os>-<arch>/`. |
| Build tags, packages and diff flags | Command arguments | golangci defaults | Passed through on each invocation. |

The launcher merges maps recursively and appends distinct list entries in order. Baseline scalar settings must agree unless the baseline defines a stronger value. A baseline linter provided elsewhere requires a substitute with both a replacement `run` command and a `why`. For example, a repository can add a generated-file exclusion:

```json
{
  "config": {
    "linters": {
      "exclusions": {
        "rules": [{"path": "^internal/generated/", "linters": ["stmtlint"]}]
      }
    }
  }
}
```

Ignore `.lint-toolchain.generated.json` and `.lint-toolchain.generated.json.tmp` in the repository root. One generated file per worktree preserves golangci's config-relative paths when a build driver enters a nested module. Concurrent invocations share the file while reading it. The launcher atomically replaces it when the baseline or overlay changes.

## External dependencies

Consumers need Git, Go for loading the project being analyzed, and Python 3.9 or newer. The first installation fetches public release assets over HTTPS. Project dependencies follow the project's usual Go module and workspace settings. Additional project-specific ruleguard Go files retain go-critic's source loading requirements. The release carries the compiled form of its own rules.

The release workflow builds both executables with Go 1.27.4. The Linux arm64 linter
requires an AArch64 userspace with glibc 2.34 or newer. On Raspberry Pi OS,
`dpkg --print-architecture` should report `arm64`; `getconf GNU_LIBC_VERSION`
prints the installed glibc version.

## Commands

Use the installer from a pinned checkout of this fork, or keep a verified copy of that revision's `toolchain/install.py` with the consumer's build tooling. Run it from anywhere in the consuming Git worktree. The installer verifies the selected bundle before forwarding the command.

```sh
python3 tools/install-lint.py install
python3 tools/install-lint.py run --build-tags=unit ./...
python3 tools/install-lint.py effective-config
python3 tools/install-lint.py stmtlint -fix ./...
```

The installer selects the executable for the host. Set Go's target environment to analyze a
different platform. For example, from amd64, lint and build pure Go code for a 64-bit Pi:

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 python3 tools/install-lint.py run ./...
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./...
```

Run each OS/architecture and tag combination separately. Cross-target cgo analysis requires
`CGO_ENABLED=1`, a target C compiler in `CC`, and the target headers and libraries. Running
a target executable or its tests requires compatible hardware or emulation.

In GitHub Actions, check out the consumer and set up its Go toolchain. Use the root action from this repository at a full commit SHA. It installs the version in the consumer's lock file. Give the step an ID such as `lint` and use its `executable` output as the lint command, or invoke the project's normal make target. Public downloads require no access token.

When `actions/checkout` uses `path`, pass the same path as the install Action's
`working-directory` input. It defaults to the workspace root. Run the lint command
from the checkout or one of its modules.

## Build and test

The release workflow builds each platform natively. To exercise packaging from a source checkout:

```sh
python3 toolchain/build.py --tag toolchain-v0.0.0 --out dist
python3 toolchain/test_release.py dist/toolchain-v0.0.0-darwin-arm64.tar.gz
```

Native Linux builds produce `linux-amd64` and `linux-arm64` archives. The release suite checks lint diagnostics in target-specific Go files and the platform metadata of cross-built binaries. The consumer test installs the archive, runs both linters and the standalone fixer, checks exclusions in a nested module, and exercises fresh and cached installs.

## Operations and security

A consumer trusts the manifest SHA-256 committed in its lock file. Installation verifies the downloaded manifest and platform archive, restricts extraction to the six expected regular files, and publishes a complete installation by atomic rename. Each download is limited to 180 MiB and each extracted bundle to 450 MiB. The cache retains three recently used bundles per platform plus any older installations still in use. Interrupted installations can leave one staging directory, reclaimed on the next install.

A checksum mismatch stops installation. Check the pin against the trusted release notes. For a missing asset, inspect the machine's OS and architecture and the release manifest. `effective-config` prints the merged policy. `config path` identifies the worktree's generated file. A warm installation can run offline once the consumer's own Go dependencies are available.

## Code map

- `build.py` and `cmd/precompile` build the native commands and compile the bundled rules.
- `stmtlint/` owns the analyzers, module registration, fixtures and standalone fixer.
- `baseline.json` and `rules.go` define the released policy.
- `manifest.py` records source revisions and platform checksums.
- `install.py` verifies and caches the release. `run.py` composes the policy and executes the requested command.
- `test_release.py` exercises an archive through a consumer checkout.
