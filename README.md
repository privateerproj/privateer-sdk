# Privateer SDK

[![OSPS Baseline](https://github.com/privateerproj/privateer-sdk/actions/workflows/osps-security-assessment.yml/badge.svg)](https://github.com/privateerproj/privateer-sdk/actions/workflows/osps-security-assessment.yml)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/12018/baseline)](https://www.bestpractices.dev/projects/12018/baseline-1)

The **Privateer SDK** provides the interface and utilities needed for developing Privateer plugins. It includes common logic, cloud provider utilities, and an evaluation framework that can be reused across multiple plugins.

## Documentation

**For complete SDK documentation, visit [privateerproj.com/developer-reference/](https://privateerproj.com/developer-reference/)**

The website includes:

- Detailed SDK overview and components
- Plugin development guides
- API reference and examples
- Best practices and patterns

In this repository:

- [Testing a plugin](docs/testing-plugins.md): run your steps against your catalog in `go test`, with no pvtr and no target.

## Quick Start

### Installation

Add the SDK to your Go project:

```bash
go get github.com/privateerproj/privateer-sdk
```

### Usage

Import the SDK in your plugin:

```go
import (
    "github.com/privateerproj/privateer-sdk/pluginkit"
    "github.com/privateerproj/privateer-sdk/config"
    "github.com/privateerproj/privateer-sdk/shared"
)
```

See the [plugin development guide](https://privateerproj.com/developer-reference/build-a-plugin/) for detailed usage examples.

Plugin binaries created with `command.NewPluginCommands` provide a `version` command. Use `version --verbose` for build details; either form returns an error if its output cannot be written.

`pvtr generate-plugin` checks output paths for conflicts, including names that differ only by case, and stages the whole scaffold before publishing files. It also parses each generated Go file and fails if one is not valid Go. Before it renders anything, it rejects a catalog whose metadata id, assessment requirement ids, applicability values or import reference ids contain characters other than letters, digits, spaces, `.`, `-`, `_` and `/`, because the templates write those values into Go and YAML without escaping them. Rendering and staging errors leave existing scaffold files intact. If a rename fails during publication, the error lists the files already published.

Without `--local-templates`, each generator invocation clones the templates into its own temporary directory and removes that checkout when it finishes.

The SDK's `pvtr search` command exits 0 when a search completes, even if no plugins match. Hub, manifest, output write and output flush failures exit 3. Unreadable configuration and invalid flags exit 4. If the search itself fails, the command still attempts to flush and preserves the search error if flushing also fails.

The SDK's `pvtr install` command exits 3 when installation succeeds but flushing its output fails. If installation or configuration handling fails first, the command preserves the original error and exit code (4 for an unreadable configuration), even if flushing also fails.

`pvtr info` and `pvtr outdated` exit 3 if writing the report fails, or if a successful command cannot flush its output. If the command already has a result or error to return, a flush failure preserves that exit status.

`pvtr list` exits 3 if the local plugin manifest cannot be read or its output cannot be written or flushed. A missing manifest counts as an empty local inventory. If the hub lookup fails, `--installable` exits 3 and `--all` warns and shows the local inventory.

`pvtr update` exits 3 when its text or JSON report cannot be written or flushed. A report error retains any update error and its exit status.

`pvtr uninstall` (including `--dry-run`) exits 3 when the operation succeeds but flushing its output fails. An earlier uninstall error keeps its original error and exit status. A flush failure does not undo a completed removal.

`pvtr update --prune` rechecks the installed release and the versions it plans to remove after downloading the update. It keeps any old entry replaced by another install and reports an incomplete prune. If the new release was removed before pruning, the old versions stay installed.

Prune errors list the old versions involved. If a binary cannot be deleted after the manifest has been saved, the old version stays unregistered and the command reports the leftover path.

`results.Summarize` reports an empty result file structure as `Not Run` when it contains an explicit empty suite list. A document without a recognized result structure produces `Unknown` and a parse error. Suites whose changes could not be reverted report `Failed` in the summary.

## API Reference

- **[pkg.go.dev Documentation](https://pkg.go.dev/github.com/privateerproj/privateer-sdk)** - Complete API reference
- **[SDK Documentation](https://privateerproj.com/developer-reference/)** - Developer guide and tutorials

### Examples

The `config`, `pluginkit` and `shared` packages carry runnable examples in
their `example_test.go` files. They appear on pkg.go.dev next to the API they
show, and `go test` runs them and checks their output, so they cannot drift
from the code. Run only the examples with:

```bash
go test ./... -run Example
```

## Local Development

### Prerequisites

- **Go 1.27.4 or later** - Required for building and testing (see [`go.mod`](go.mod))
- **Make** - For using the Makefile build targets

### Building

```bash
make build
```

### Testing

Run all tests:

```bash
make test
```

Run tests with coverage:

```bash
make testcov
```

### Available Make Targets

- `make build` - Build all packages
- `make test` - Run tests and vet checks
- `make testcov` - Run tests with coverage report
- `make tidy` - Clean up go.mod dependencies
- `make quick` - Alias for `make build`
- `make fuzz` - Run every fuzz target (see [docs/fuzzing.md](docs/fuzzing.md))

## Project Structure

```bash
privateer-sdk/
├── command/        # CLI command utilities
├── config/         # Configuration management
├── pluginkit/      # Core plugin kit functionality
├── shared/         # Shared plugin interfaces
└── utils/          # Utility functions
```

## Contributing

We welcome contributions! See our [Contributing Guidelines](https://github.com/privateerproj/.github/blob/main/.github/CONTRIBUTING.md) for details.

All contributions are covered by the [Apache 2 License](https://github.com/privateerproj/privateer-sdk?tab=Apache-2.0-1-ov-file) at the time the pull request is opened, and all community interactions are governed by our [Code of Conduct](https://github.com/privateerproj/.github/blob/main/.github/CODE_OF_CONDUCT.md).

## Security

For vulnerability reporting, please reference our [Security Policy](https://github.com/privateerproj/.github/blob/main/.github/SECURITY.md). Please do not open public issues for security vulnerabilities or questions. Report them privately through [GitHub private vulnerability reporting](https://github.com/privateerproj/privateer-sdk/security/advisories/new) instead.

See the [Security Policy](https://github.com/privateerproj/.github/blob/main/.github/SECURITY.md) for the project's EU Cyber Resilience Act (CRA) readiness statement.

## Helpful Links

- **[Privateer SDK](https://github.com/privateerproj/privateer-sdk)** - SDK for developing Privateer plugins
- **[Privateer Documentation](https://privateerproj.com)** - Complete documentation site
- **[Example Plugin](https://github.com/privateerproj/raid-wireframe)** - Reference implementation
