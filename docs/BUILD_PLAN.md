# Vishwakarma build plan

> **Reconstructed on 2026-12-28.** The original plan file was lost and was never committed. This version is rebuilt from the README and the code at `36603d9`.
>
> - **[recovered]** is stated in the README or visible in the code.
> - **[proposed]** is new detail filling a gap. It may differ from the original, so review it before relying on it.

## Goal [recovered]

A canvas-based infrastructure designer that outputs real, plan-able `.tf` files. The user composes infrastructure visually and gets idiomatic, multi-file Terraform. It is open source, self-hosted and schema-driven, and nothing leaves the user's machine.

**Non-goals:** managing Terraform state, running `apply`, replacing CI/CD.

## Principles [recovered]

1. **One document.** `graph.Project` is the save format, the API payload and the codegen input. There is no second representation.
2. **Generated `.tf` files are ordinary Terraform** and are expected to be edited by hand.
3. **Emit through `hclwrite`,** never string templates. A non-zero `terraform fmt -check` is a codegen bug.
4. **Values are tagged** (`literal`, `reference`, `variable`, `expression`, `unset`), so a reference can never become a quoted string.
5. **Edges own references between nodes,** so renames cannot leave dangling strings.
6. **Output is deterministic.** A no-op edit produces no diff.
7. **Schemas come from Terraform,** never from a hand-maintained resource list.
8. **Raw HCL is always available** for whatever the forms cannot express.
9. **Shell out to the user's `terraform`** rather than reimplementing its rules.

## Architecture

```text
web/ (React + xyflow)
  │  built into internal/ui, embedded in the program
  ▼
internal/server ── HTTP API ──┬── internal/graph      document and validation
                              ├── internal/codegen    graph → HCL, source map
CLI: cmd/vishwakarma ─────────┼── internal/schema     providers and modules: fetch, cache, validate
                              ├── internal/infer      suggested connections
                              ├── internal/export     diff, confirm and write files
                              ├── internal/hclimport  HCL → graph, form ↔ raw
                              ├── internal/tfexec     terraform binary wrapper
                              └── internal/tfcheck    terraform validate, mapped to nodes
```

`cmd/gentypes` writes `web/src/types.gen.ts` from the Go types, and a test fails when it is out of date. `scripts/` and `npm/` hold the release packaging.

## Milestones

| | Milestone | Status | Depends on |
|---|---|---|---|
| M0 | Codegen spike | done | |
| M1 | Provider schema pipeline | done | |
| M2 | Codegen hardening | done | M0, M1 |
| M3 | HTTP API | done | M2 |
| M4 | Canvas UI (React + xyflow) | done | M3 |
| M5 | Multi-file layout, raw-mode editor, export diff | done | M4 |
| M6 | Packaging: `npx vishwakarma`, embedded binary | built, not released | M4 |
| M7 | Round-trip import (HCL → canvas) | done | M2, M4 |
| M8 | Multi-provider conformance and module nodes | done | M2, M4 |

Milestone names and order are [recovered]. The dependency column is [proposed].

### M0: Codegen spike (done) [recovered]

- [x] Graph document, `Value` union and structural validation
- [x] Resource, data, module, variable, output, local, provider and backend emission
- [x] Dependency ordering with cycle detection
- [x] File per group, plus `--single-file`
- [x] Raw mode, `depends_on`, `lifecycle`
- [x] Source map from node ID to file and line span
- [x] Golden tests for both example projects
- [x] `export` and `validate` commands

### M1: Provider schema pipeline (done) [recovered]

- [x] Scratch workspace → `init` → `providers schema -json`
- [x] Type decoding, nested attributes and nested blocks
- [x] Cache keyed by exact resolved version
- [x] Settable versus referenceable attributes
- [x] `schema fetch`, `schema list`, `schema show`
- [x] Checked against `hashicorp/aws` and `hashicorp/azurerm`

### M2: Codegen hardening (done)

The three workstreams are [recovered] from the README. The tasks are [proposed].

**Fix first (done).** Gaps found in the M0/M1 code while rebuilding this plan, each with a regression test except the `go.mod` cleanup:

- [x] **Several edges into one attribute** become a list, or an error when the schema says the attribute takes a single value. They used to overwrite each other.
- [x] **Group file names** must be plain `.tf` names and cannot be reserved files, Terraform override files, or names differing only by case.
- [x] **`Node.Provider` is gone;** `meta.provider` is the one field. The document format is now version 2, and version 1 files are migrated on load.
- [x] **Ordering sees every reference:** nested blocks at any depth, `count` / `for_each`, `replace_triggered_by`, indexed references and raw bodies.
- [x] **Edges to a `count` or `for_each` node** must set `targetInstance`: an index or key, or `"*"` for all.
- [x] **`id` is reserved only at the top level,** so nested blocks keep theirs.
- [x] `go mod tidy`

**Schema-driven ordering**

- [x] `export` and `validate` use cached schemas for attribute order and list types
- [x] Support projects with several providers; each node uses its own provider's schema
- [x] Use only a cached version that meets the project's version constraint
- [x] Fall back to alphabetical, with a note, when no matching schema is cached
- [x] Order attributes inside nested blocks by schema as well

**Schema validation (done)**

- [x] Report unknown types and attributes, missing required arguments, assignments to computed attributes, literal type mismatches and block count limits, each tied to a node and field
- [x] Run it in `validate` against cached schemas; `--terraform` uses terraform instead, which checks the version it actually selects

**Edge inference (done)**

- [x] Given two nodes, rank likely connections, such as `aws_subnet.vpc_id` → `aws_vpc.id`
- [x] Derive candidates from attribute names and types; provider schemas carry no relationship data, so results are suggestions
- [x] Return an ambiguous match as choices and never pick silently

**`terraform validate` loop (done)**

- [x] Generate to a scratch directory, run `init` and `validate -json`, and decode the diagnostics
- [x] Map file and line to a node through the source map, including problems inside a module's own files
- [x] Reuse the initialized workspace while provider pins are unchanged; skip `init` when nothing it acts on has changed
- [x] Expose it as `validate --terraform`

**Done when:** both examples pass `fmt -check` and `validate` using schema order, a deliberately broken graph reports the correct node, and every code fix under "Fix first" has a regression test.

### M3: HTTP API (done) [scope proposed]

- [x] `vishwakarma serve`, bound to `127.0.0.1` by default
- [x] Host and Origin checks, so other websites cannot drive the local server
- [x] Load and save the project (`.vishwakarma.json`), with atomic writes and conflict detection
- [x] Generate a preview, export, validate and suggest edges
- [x] Search resource types and fetch **one type's schema at a time**; the full AWS schema is about 16 MB
- [x] Stream progress for schema fetches, which can take minutes, and support cancellation
- [x] Confine all file access to the project directory

**Done when:** everything the CLI does with a graph can be done over HTTP, with handler tests.

### M4: Canvas UI (done)

React and xyflow are [recovered]. The scope is [proposed].

- [x] Searchable palette built from the schema
- [x] Add, move, connect, group and delete nodes, with undo and redo
- [x] Property forms generated from schema types, including nested blocks
- [x] A literal / reference / variable / expression switch on every field
- [x] Edge creation using M2 suggestions, with a picker when ambiguous
- [x] Editors for variables, outputs, locals and providers
- [x] Live HCL preview, and diagnostics shown on the node and field
- [x] TypeScript types generated from the Go document types

**Done when:** the three-tier VPC example can be built from an empty canvas, with no hand-edited JSON, and passes `terraform validate`.

### M5: Multi-file layout, raw-mode editor, export diff (done)

The three features are [recovered]. The tasks are [proposed].

- [x] Assign groups to files and preview the resulting file tree
- [x] HCL editor for raw nodes, with syntax errors shown inline
- [x] Convert form → raw; allow raw → form only when nothing would be lost
- [x] Show a per-file diff before writing
- [x] Detect hand-edited files and never overwrite them without confirmation
- [x] Handle stale files after a group is renamed or removed

**Done when:** re-exporting an unchanged project writes nothing, and a hand edit is never lost silently.

### M6: Packaging (built, not released)

`npx vishwakarma` and the embedded binary are [recovered]. The tasks are [proposed].

- [x] Embed the built UI with `go:embed`, giving one binary
- [x] Release builds for Linux, macOS and Windows on amd64 and arm64, with checksums
- [x] npm wrapper with one package per platform
- [x] CI for tests, golden files and an end-to-end `terraform validate`
- [x] Clear message when `terraform` is missing
- [x] One-command install (`scripts/install.sh`, `scripts/install.ps1`), attached to each release
- [x] Terraform is downloaded, with its signature checked, when there is none (`vishwakarma setup`, or on first start)

Still open:

- [x] First run of the CI workflow: tests pass on Linux, macOS and Windows (2026-12-28)
- [ ] First run of the release workflow and of `install.ps1`, which has not been run anywhere yet
- [ ] First release: add the `NPM_TOKEN` secret, then push a tag such as `v0.1.0`

**Done when:** `npx vishwakarma` opens a working canvas on a clean machine that has only Node and Terraform. So far this has been tried with locally packed packages on Linux x64.

### M7: Round-trip import (HCL → canvas) (done) [scope proposed]

- [x] Parse a directory of `.tf` files into a `graph.Project`
- [x] Turn simple references into edges and keep complex ones as expressions
- [x] Import anything the model cannot represent as a raw node, never dropping it
- [x] Preserve comments where possible and report what was not preserved
- [x] Preserve the file layout as groups, and lay out nodes automatically

**Done when:** both examples survive export → import → export with identical output.

### M8: Multi-provider conformance and module nodes (done)

`azurerm`, `google` and module nodes are [recovered]. The tasks are [proposed].

- [x] One golden example each for `azurerm` and `google`, validated in CI
- [x] A project mixing providers and aliases
- [x] Module inputs and outputs read from the module source, giving module nodes forms and edges
- [x] Module version pinning. `version` is now a field of the node; the document format is version 3, and older files are migrated on load.

**Done when:** all three providers pass the same conformance suite with no provider-specific code. The suite is `scripts/conformance.sh`.

## Verification for every milestone [recovered]

```bash
go test ./...
```

```bash
go run ./cmd/vishwakarma export --graph examples/three-tier-vpc.json --out /tmp/vk && cd /tmp/vk && terraform init -backend=false && terraform validate && terraform fmt -check
```

Regenerate golden files only after an intentional output change:

```bash
go test ./internal/codegen -update
```

## Main risks [proposed]

| Risk | Mitigation |
|---|---|
| Edge inference guesses wrong | Suggest and rank; never connect silently |
| Large schemas slow the UI | Serve one type at a time |
| `init` makes validation slow | Reuse the scratch workspace; run on demand or debounced |
| Import loses information | Fall back to raw nodes; report every loss |
| Export destroys hand edits | Diff and confirm before writing |

## Decisions

- **Inferred edges always need confirmation,** even with a single candidate. The best one is preselected, so accepting it takes one keypress.
- **Imported files count as edited by hand,** so the first export over them asks before replacing anything.

## Open decisions

1. Is OpenTofu supported alongside Terraform? Only `terraform` is looked for today.
2. The Go module path is `github.com/prashanth/vishwakarma`, but the repository is `github.com/prashlkam/Vishwakarma`, so `go install` from GitHub does not work. Rename the module?
