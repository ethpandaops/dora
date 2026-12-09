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
- `docs/`: Auto-generated Swagger API documentation (`docs.go`, `swagger.json`, `swagger.yaml`)

## Build & CI Checks

Run these checks locally to match `.github/workflows/_shared-check.yaml` and `check-typos.yaml`:

```bash
make build-ui   # or: mkdir -p ui-package/dist && touch ui-package/dist/dummy
gofmt -s -w .
go vet ./...
staticcheck ./...
go test -race -vet=off ./...
make api-docs
typos
```

## Gotchas

- **`ui-package/dist` `go:embed` prerequisite**: `ui-package/uipackage.go` embeds `dist/*`, which is gitignored. On a fresh clone, `go vet`, `staticcheck`, and `go test` fail until `make build-ui` (or the dummy-file placeholder used in CI: `mkdir -p ui-package/dist && touch ui-package/dist/dummy`) has been run.
- **Auto-generated `docs/`**: Do not hand-edit files in `docs/`. Regenerate them with `make api-docs` whenever Swagger handler annotations change; CI verifies that `git status --porcelain docs/` is clean after running `make api-docs`.
- **Typos check**: CI runs `typos` configured via `_typos.toml`; check new identifiers, templates, and docs locally before pushing.
