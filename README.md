<p align="center">
  <img alt="golangci-lint logo" src="assets/go.png" height="150" />
  <h3 align="center">golangci-lint</h3>
  <p align="center">Fast linters runner for Go</p>
</p>

---

`golangci-lint` is a fast Go linters runner.

It runs linters in parallel, uses caching, supports YAML configuration,
integrates with all major IDEs, and includes over a hundred linters.

## Build this fork

From a checkout of this branch, run `go build ./cmd/golangci-lint`. The main module pins a patch to x/tools v0.53.0. The goimports formatter creates one discovery session per formatter instance and reuses it across files that need missing imports. Files that need no discovery skip the environment lookup. An embedding project must carry the x/tools replacement in its own main module. The release builder also uses a go-critic fork for its precompiled ruleguard files. The ordinary gocritic adapter uses the upstream checker API.

When checking this checkout with `gomoddirectives` enabled, add `golang.org/x/tools` and `github.com/go-critic/go-critic` to `linters.settings.gomoddirectives.replace-allow-list` to permit these replacements.

For release builds with the stmtlint plugin, the baseline and the GitHub Action, see the [Go lint toolchain](toolchain/README.md).

## Incremental lint cache

The default linters can reuse a package's diagnostics after a dependency edit. The package's own files and linter settings must match. For type-aware checks, each direct import's compiler export data and the analyzer facts visible through that import must also match. Changes to a method signature or a Staticcheck deprecation fact invalidate the affected checks.

Adapters that read dependency source or have undeclared inputs retain their existing cache policy. An adapter can declare `WithExportDataInputs` when its analyzer and prerequisites use only compiler exports and analysis facts from imports. Syntax-only adapters that read only their own package can declare `WithPackageLocalInputs`. Both use the existing on-disk cache and its five-day unused-entry retention.

## Install `golangci-lint`

- [On my machine](https://golangci-lint.run/docs/welcome/install/local);
- [On CI/CD systems](https://golangci-lint.run/docs/welcome/install/ci).

## Documentation

Documentation is hosted at https://golangci-lint.run.

## Social Networks

[![Join Slack](https://img.shields.io/badge/Slack-4285F4?logo=slack&logoColor=white)](https://gophers.slack.com/archives/CS0TBRKPC)
[![Follow on Mastodon](https://img.shields.io/badge/Mastodon-6364FF?logo=mastodon&logoColor=white)](https://fosstodon.org/@golangcilint)
[![Follow on Bluesky](https://img.shields.io/badge/Bluesky-0a7aff?logo=bluesky&logoColor=white)](https://bsky.app/profile/golangci-lint.run)
[![Follow on Twitter](https://img.shields.io/badge/Twitter-1DA1F2?logo=x&logoColor=white)](https://twitter.com/golangci)

## Support Us

`golangci-lint` is a free and open-source project built by volunteers.

If you value it, consider supporting us, we appreciate it! :heart:

[![Golangci-lint](https://img.shields.io/badge/Support-golangci_lint-blue?style=for-the-badge)](https://donate.golangci.org)
[![Linter Authors](https://img.shields.io/badge/Support-Linter_Authors-blue?style=for-the-badge)](https://golangci-lint.run/docs/product/thanks/)

## Badges

![Build Status](https://github.com/golangci/golangci-lint/workflows/CI/badge.svg)
[![License](https://img.shields.io/github/license/golangci/golangci-lint)](/LICENSE)
[![Release](https://img.shields.io/github/release/golangci/golangci-lint.svg)](https://github.com/golangci/golangci-lint/releases/latest)
[![Docker](https://img.shields.io/docker/pulls/golangci/golangci-lint)](https://hub.docker.com/r/golangci/golangci-lint)
[![GitHub Releases Stats of golangci-lint](https://img.shields.io/github/downloads/golangci/golangci-lint/total.svg?logo=github)](https://somsubhra.github.io/github-release-stats/?username=golangci&repository=golangci-lint)

## Contributors

This project exists thanks to all the people who contribute. [How to contribute](https://golangci-lint.run/docs/contributing/).

<a href="https://github.com/golangci/golangci-lint/graphs/contributors">
  <img src="https://opencollective.com/golangci-lint/contributors.svg?width=890&button=false&skip=golangcidev,CLAassistant,renovate,fossabot,golangcibot,kortschak,golangci-releaser,dependabot%5Bbot%5D" />
</a>

## Sponsors

<p>&nbsp;</p>
<p float="left">
  <a href="https://www.jetbrains.com/go/?utm_source=OSS&utm_medium=referral&utm_campaign=golangci" target="_blank">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="assets/goland-white.svg">
      <source media="(prefers-color-scheme: light)" srcset="assets/goland.svg">
      <img alt="The complete IDE crafted for professional Go developers." src="assets/goland.svg" width="150" />
    </picture>
  </a>
</p>
