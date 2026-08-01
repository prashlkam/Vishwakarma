# Vishwakarma (विश्वकर्मा)

**A canvas-based infrastructure designer that outputs real, plan-able `.tf` files.**

Most visual Terraform tools run backwards: you write HCL, they draw a picture. Vishwakarma goes the other direction — compose infrastructure on a canvas, get idiomatic multi-file Terraform out. The generated `.tf` files are the source of truth from the moment they're written; Terraform never knows a GUI was involved.

Open-source, self-hosted, schema-driven. Nothing leaves your machine.

> **Status: M0 (codegen) and M1 (schema pipeline) complete.** The graph → HCL engine and the provider schema ingestion both work and are verified against real Terraform. There is no canvas UI yet — see the roadmap below.

## What works today

Generate Terraform from a graph document:

```bash
go run ./cmd/vishwakarma export --graph examples/three-tier-vpc.json --out ./out
go run ./cmd/vishwakarma export --graph examples/three-tier-vpc.json --stdout
go run ./cmd/vishwakarma validate --graph examples/three-tier-vpc.json
```

A graph document (`examples/*.json`) becomes conventional Terraform, split across `providers.tf`, `variables.tf`, `outputs.tf`, `locals.tf`, and one file per group. Both example projects pass `terraform fmt -check` with an empty diff and `terraform validate` against the real `hashicorp/aws` provider.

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

Provider binaries are **not** cached — they run to hundreds of megabytes each and only help when fetching a second version of a provider you already have, which the schema cache already makes free. They download into a scratch directory and are discarded with it. Set `TF_PLUGIN_CACHE_DIR` yourself if you want them kept.

### Design notes

- **`hclwrite`, not string templates.** Output is formatted by the same library `terraform fmt` uses, so it's idiomatic by construction rather than by post-processing.
- **The `Value` union is load-bearing.** Every attribute is tagged `literal`, `reference`, `variable`, `expression`, or `unset`. That tag is the difference between `vpc_id = aws_vpc.main.id` and `vpc_id = "aws_vpc.main.id"` — the latter passes `terraform validate` and is completely wrong. See `internal/graph/value.go`.
- **Edges are the single source of truth for references.** An attribute edge is resolved into a reference at generation time, so renaming a node can never leave a dangling string.
- **Deterministic ordering.** Dependencies precede dependents (topological, ties broken by address); attributes follow schema order once a provider schema is wired in, alphabetical until then. Without this, a no-op edit scrambles the file and the tool becomes useless in review.
- **Raw HCL escape hatch.** Any node can switch to `"mode": "raw"` and carry hand-written HCL — `dynamic` blocks, complex `for_each`, anything the form model can't express — while staying wired into the graph for ordering and `depends_on`. See `examples/raw-escape-hatch.json`.
- **Source maps.** Codegen records the line span of every node's block, which is what will let `terraform validate` diagnostics land on the offending canvas node instead of in an opaque error list.
- **Schemas come from Terraform, never from a hand-maintained list.** `terraform providers schema -json` only reports providers installed in an initialized directory, so the fetcher synthesizes a scratch workspace with a pinned `required_providers` block, runs `init`, then asks. It exits 0 with an empty document when that hasn't happened, so an empty result is treated as an error rather than an empty palette.
- **Computed-only attributes are excluded from forms and are exactly the edge targets.** `id` and `arn` can't be assigned but are what a reference points at; `optional+computed` attributes are both. See `Attribute.Settable` / `ReadOnly` in `internal/schema/types.go`.

## Verification

```bash
go test ./...
```

Golden-file tests in `internal/codegen/testdata/` pin the exact output of both examples. Regenerate them deliberately after an intentional change:

```bash
go test ./internal/codegen -update
```

To check against real Terraform end to end (needs network on first run to fetch the provider):

```bash
go run ./cmd/vishwakarma export --graph examples/three-tier-vpc.json --out /tmp/vk && cd /tmp/vk && terraform init -backend=false && terraform validate && terraform fmt -check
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
| M2 | Codegen hardening — schema-driven ordering, edge inference, `terraform validate` loop | next |
| M3 | HTTP API | |
| M4 | Canvas UI (React + xyflow) | |
| M5 | Multi-file layout, raw-mode editor, export diff | |
| M6 | Packaging — `npx vishwakarma`, embedded binary | |
| M7 | Round-trip import (HCL → canvas) | |
| M8 | Multi-provider conformance (`azurerm`, `google`) + module nodes | |

The full plan lives in the project plan file.

## Non-goals

Managing Terraform state or running `apply`. This is an authoring tool, not a CI/CD replacement.
