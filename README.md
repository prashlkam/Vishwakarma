# Vishwakarma (विश्वकर्मा)

**A canvas-based infrastructure designer that outputs real, plan-able `.tf` files.**

Most visual Terraform tools run backwards: you write HCL, they draw a picture. Vishwakarma goes the other direction — compose infrastructure on a canvas, get idiomatic multi-file Terraform out. The generated `.tf` files are the source of truth from the moment they're written; Terraform never knows a GUI was involved.

Open-source, self-hosted, schema-driven. Nothing leaves your machine.

> **Status: every milestone, M0 to M8, is built.** The canvas, the HTTP API, export with diffs, import and modules all work and are checked against real Terraform. Nothing has been released yet, so for now you install it from source.

## Getting started

> The first release is not out yet, so until then use [From source](#from-source).

One command installs everything, for your user only. On Linux and macOS:

```bash
curl -fsSL https://github.com/prashlkam/Vishwakarma/releases/latest/download/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://github.com/prashlkam/Vishwakarma/releases/latest/download/install.ps1 | iex
```

Then, in the folder where your Terraform should live:

```bash
vishwakarma
```

The installer checks the download against its checksum and puts the program on your `PATH`. If you have no Terraform, Vishwakarma downloads the latest one from HashiCorp, checks its signature, and keeps it in `~/.cache/vishwakarma/terraform/` for its own use. Your own Terraform is always used if it is on your `PATH`; you need one there to run `plan` and `apply` yourself. Run the same command again to update. The top of [install.sh](scripts/install.sh) lists the settings.

### From source

With Go and Node installed, this builds and installs the program in one step:

```bash
git clone https://github.com/prashlkam/Vishwakarma.git && Vishwakarma/scripts/install.sh --from-source
```

### Using it

`vishwakarma` opens the canvas in your browser. The project is saved as `.vishwakarma.json` in that folder, and **Export** writes the `.tf` files next to it. The server listens on `127.0.0.1` only and refuses requests from other websites.

- **Add** resources from the palette, which comes from the provider's own schema. The first use of a provider downloads that schema.
- **Connect** two nodes by drawing a line. Likely connections are suggested, and you choose; nothing is connected silently.
- **Use modules** from a registry, a repository or a local folder. Their inputs become a form and their outputs can be connected. Registry modules are pinned to the version that was read.
- **Edit** a node as a form, or as HCL for whatever the form cannot express.
- **Check with Terraform** runs `terraform validate` and shows each problem on its node.
- **Export** shows a diff first. Files you edited by hand are never replaced without your confirmation.
- **Import** reads existing `.tf` files onto the canvas and lists anything that could not be kept.

## Command line

Everything also works without the canvas:

```bash
go run ./cmd/vishwakarma export --graph examples/three-tier-vpc.json --out ./out
go run ./cmd/vishwakarma export --graph examples/three-tier-vpc.json --out ./out --diff
go run ./cmd/vishwakarma validate --graph examples/three-tier-vpc.json
go run ./cmd/vishwakarma import --dir ./out --out imported.json
go run ./cmd/vishwakarma suggest --graph examples/three-tier-vpc.json <node> <node>
```

`export` stops if it would replace a file that was edited by hand; `--diff` shows the changes without writing, and `--force` replaces the files anyway. It keeps track of what it wrote in `.vishwakarma-export.json`.

A graph document (`examples/*.json`) becomes conventional Terraform, split across `providers.tf`, `variables.tf`, `outputs.tf`, `locals.tf`, and one file per group. The examples cover AWS, Azure, Google, a project that mixes providers and aliases, and modules. All of them pass `terraform fmt -check` with an empty diff and `terraform validate` against the real providers.

Export uses a cached provider schema when there is one, to put required arguments first and to write edges into list attributes as lists. Fetch the version your project pins, for example:

```bash
go run ./cmd/vishwakarma schema fetch "hashicorp/aws@~> 5.0"
```

Or fetch everything a project uses, modules included:

```bash
go run ./cmd/vishwakarma schema fetch --graph examples/modules.json
```

`validate` checks every node against its cached provider schema, without running Terraform. It reports all problems at once: unknown types, arguments and blocks, missing required arguments, assignments to read-only attributes, literals of the wrong type, and too many or too few blocks. Expressions are not evaluated, and only the type of a raw node is checked.

To check a graph with real Terraform instead, with each problem reported on the node that caused it:

```bash
go run ./cmd/vishwakarma validate --graph examples/three-tier-vpc.json --terraform
```

Add `--json` for machine-readable output. Relative module sources and files resolve against the graph document's directory; use `--dir` to change that. Nothing is written there.

The first run downloads the project's providers, which stay in `${XDG_CACHE_HOME:-~/.cache}/vishwakarma/validate/` so later runs take seconds. Only one workspace is kept, and changing a provider pin replaces it. AWS alone takes about 800 MB; the directory is safe to delete.

Ingest provider schemas straight from Terraform:

```bash
go run ./cmd/vishwakarma schema fetch aws
go run ./cmd/vishwakarma schema fetch hashicorp/azurerm@4.0.0
go run ./cmd/vishwakarma schema list
go run ./cmd/vishwakarma schema show aws --resource aws_vpc
```

Schemas are cached under `${XDG_CACHE_HOME:-~/.cache}/vishwakarma/schemas/<address>/<version>/`, keyed by the exact resolved version — a version bump is a cache miss by construction. A cold fetch takes minutes (most of it downloading the provider); a cached exact version resolves in under half a second.

Verified against two providers with no code changes between them:

| Provider | Version | Resources | Data sources | Cached schema |
|---|---|---|---|---|
| `hashicorp/aws` | 6.57.1 | 1687 | 673 | 16.3 MB |
| `hashicorp/azurerm` | 5.0.1 | 1103 | 394 | 2.7 MB |

Modules are read the same way: their variables and outputs, straight from their source. Modules in a local folder are read afresh every time; others are downloaded once by `terraform get` and cached per version.

```bash
go run ./cmd/vishwakarma module fetch terraform-aws-modules/vpc/aws --version "~> 5.0"
go run ./cmd/vishwakarma module show ./examples/modules/service
```

Fetching a schema does **not** keep the provider binaries — they run to hundreds of megabytes each and only help when fetching a second version of a provider you already have, which the schema cache already makes free. They download into a scratch directory and are discarded with it. Set `TF_PLUGIN_CACHE_DIR` yourself if you want them kept.

### Design notes

- **`hclwrite`, not string templates.** Output is formatted by the same library `terraform fmt` uses, so it's idiomatic by construction rather than by post-processing.
- **The `Value` union is load-bearing.** Every attribute is tagged `literal`, `reference`, `variable`, `expression`, or `unset`. That tag is the difference between `vpc_id = aws_vpc.main.id` and `vpc_id = "aws_vpc.main.id"` — the latter passes `terraform validate` and is completely wrong. See `internal/graph/value.go`.
- **Edges are the single source of truth for references.** An attribute edge is resolved into a reference at generation time, so renaming a node can never leave a dangling string. Several edges into one attribute become a list, and an edge to a `count` or `for_each` node names its instance with `targetInstance` (an index or key, or `"*"` for all).
- **Deterministic ordering.** Dependencies precede dependents (topological, ties broken by address); attributes follow schema order (required first) when a schema matching the project's version constraint is cached, and alphabetical order otherwise, with a note saying so. Without this, a no-op edit scrambles the file and the tool becomes useless in review.
- **Raw HCL escape hatch.** Any node can switch to `"mode": "raw"` and carry hand-written HCL — `dynamic` blocks, complex `for_each`, anything the form model can't express — while staying wired into the graph for ordering and `depends_on`. See `examples/raw-escape-hatch.json`.
- **Source maps.** Codegen records the line span of every node's block, which is what lets `terraform validate` diagnostics land on the offending node instead of in an opaque error list.
- **Schemas come from Terraform, never from a hand-maintained list.** `terraform providers schema -json` only reports providers installed in an initialized directory, so the fetcher synthesizes a scratch workspace with a pinned `required_providers` block, runs `init`, then asks. It exits 0 with an empty document when that hasn't happened, so an empty result is treated as an error rather than an empty palette.
- **Computed-only attributes are excluded from forms and are exactly the edge targets.** `id` and `arn` can't be assigned but are what a reference points at; `optional+computed` attributes are both. See `Attribute.Settable` / `ReadOnly` in `internal/schema/types.go`.

## Verification

```bash
go test ./...
```

```bash
npm --prefix web test
```

Golden-file tests in `internal/codegen/testdata/` pin the exact output of every example. Regenerate them deliberately after an intentional change:

```bash
go test ./internal/codegen -update
```

After changing the Go types the canvas uses, regenerate their TypeScript version:

```bash
go run ./cmd/gentypes > web/src/types.gen.ts
```

To put every example through export, `terraform fmt`, `terraform validate` and import against real Terraform (the first run downloads a gigabyte or two of providers; name an example to run only that one):

```bash
scripts/conformance.sh
```

`terraform fmt -check` exiting non-zero is a codegen bug, not a formatting nit.

To check the schema pipeline end to end (needs network; a cold AWS fetch takes minutes):

```bash
go run ./cmd/vishwakarma schema fetch aws && go run ./cmd/vishwakarma schema show aws --resource aws_subnet
```

`vpc_id` must appear first as `required`, and `id` must appear under referenceable outputs but never as an argument.

## Roadmap

| | Milestone | Status |
|---|---|---|
| M0 | Codegen spike — graph → `.tf` via `hclwrite` | done |
| M1 | Provider schema pipeline (`terraform providers schema -json`, cached per version) | done |
| M2 | Codegen hardening — schema-driven ordering, edge inference, `terraform validate` loop | done |
| M3 | HTTP API | done |
| M4 | Canvas UI (React + xyflow) | done |
| M5 | Multi-file layout, raw-mode editor, export diff | done |
| M6 | Packaging — `npx vishwakarma`, embedded binary | built, not released |
| M7 | Round-trip import (HCL → canvas) | done |
| M8 | Multi-provider conformance (`azurerm`, `google`) + module nodes | done |

The full plan is in [docs/BUILD_PLAN.md](docs/BUILD_PLAN.md).

To cut a release, push a tag such as `v0.1.0`: the release workflow builds every platform with `scripts/build.sh` and publishes the GitHub release with its installers, plus the npm packages if the `NPM_TOKEN` secret is set.

## Non-goals

Managing Terraform state or running `apply`. This is an authoring tool, not a CI/CD replacement.
