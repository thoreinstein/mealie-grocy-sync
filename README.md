# mealie-grocy-sync

Deducts the ingredients of cooked Mealie recipes from Grocy stock.

So far the service creates its database and answers `GET /health` on port 8080.
It does not poll Mealie or change Grocy yet.

## Settings

| Variable | Default | |
|---|---|---|
| `MEALIE_URL`, `MEALIE_TOKEN` | required | |
| `GROCY_URL`, `GROCY_API_KEY` | required | |
| `TZ` | required | Decides which local day a cook belongs to, such as `America/New_York` |
| `DRY_RUN` | `true` | Only `false` allows changes to Grocy |
| `POLL_INTERVAL_SECONDS` | `600` | |
| `START_AFTER_CREATED_AT` | unset | Where the first poll begins, such as `2026-12-26T00:00:00Z` |
| `DB_PATH` | `/data/mealie-grocy-sync.db` | Keep `/data` on a volume |

## Commands

`mealie-grocy-sync` runs the service. `mealie-grocy-sync seed-foods` adds a row
to `ingredient_mappings` for each Mealie food that has none, with no Grocy
product. It uses the same settings, never changes an existing row, and is safe
to run again.

## Development

```sh
nix develop
go test ./...
docker build -t mealie-grocy-sync .
```
