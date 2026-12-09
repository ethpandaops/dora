# Dora the Explorer

Lightweight Ethereum beacon chain and execution layer explorer built by ethPandaOps for devnets, testnets, and mainnet.

## Repository Layout

- `clients/`: Consensus (`consensus/`) and execution (`execution/`) RPC clients and client pools
- `indexer/`: Beacon chain, execution layer, and fork-specific indexers
- `db/`: SQLite and PostgreSQL schema migrations and query layer
- `dbtypes/`: Database row models and serialization structs
- `handlers/`: HTTP page handlers and REST API handlers (`handlers/api/`)
- `services/`: Application service layer aggregating indexer and DB data for handlers
- `templates/`: Go HTML templates rendered by page handlers
- `ui-package/`: Frontend React/TypeScript assets bundled into `ui-package/dist/`
- `docs/`: Auto-generated Swagger API documentation only (`docs.go`, `swagger.json`, `swagger.yaml`). Do not hand-edit files in `docs/`; regenerate with `make api-docs`.

## Build & CI Checks

Run these checks locally before opening or updating a PR (they match `.github/workflows/_shared-check.yaml` and `check-typos.yaml`):

```bash
gofmt -s -w .
go vet ./...
staticcheck ./...
go test -race -vet=off ./...
make api-docs
make build-ui
typos
```

Note: CI verifies that `git status --porcelain docs/` is clean after running `make api-docs`, so always commit regenerated Swagger artifacts when API handler annotations change.

## PR Scoping & Fork Lifecycle

- Keep PR diffs strictly scoped to the target fork, EIP, or feature.
- Remove rejected or spec-conflicting EIP code, templates, and schema paths cleanly when a fork drops them. Keep deferred optional EIP support gated behind config or fork checks rather than deleting it prematurely.
- Split mechanical cleanups, formatting sweeps, and unrelated refactors into separate PRs.
