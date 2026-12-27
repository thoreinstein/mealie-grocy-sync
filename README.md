# mealie-grocy-sync

Deducts the ingredients of cooked Mealie recipes from Grocy stock.

The service polls Mealie for new cooks and answers `GET /health` on port 8080.
A cook that needs no review is deducted from Grocy, or only logged when
`DRY_RUN` is `true`.

## Which cooks need review

A recipe counts at most once per local day.

- A cook note that mentions a substitution or a change of batch size goes to
  `review_queue`. Any other cook note is ready to deduct.
- Mealie's "I Made This" button counts as a cook note, even without any text.
- The nightly meal plan job logs planned recipes whether or not they were
  cooked. Its events go to `review_queue` unless a cook note covers the same
  recipe and day, before or after.

## How a cook is deducted

Each ingredient is looked up in `ingredient_mappings` by its food and unit. The
amount taken is the quantity times `factor`. A food listed twice in a recipe is
taken once, for the total. Section headers are skipped, and so are foods whose
row, or row without a unit, has `is_tracked` set to 0.

An ingredient that cannot be deducted goes to `review_queue`, and the rest of
the cook goes ahead:

| Reason | |
|---|---|
| `unlinked_ingredient` | The line has no Mealie food |
| `unmapped_food` | The food has no Grocy product |
| `missing_unit_conversion` | The food has no `factor` for this unit |
| `missing_quantity` | The line does not say how much |
| `insufficient_stock` | Grocy has too little, and nothing was taken |
| `grocy_error` | Grocy refused or could not be reached, and nothing was taken |
| `unconfirmed` | Grocy did not answer clearly, so check its stock journal before deducting by hand |

`deduction_log` has a row for each amount sent to Grocy, with the transaction
ID that undoes it. The row is written before the request, and no deduction is
ever sent twice. A cook handled in a dry run is not deducted later.

## Settings

| Variable | Default | |
|---|---|---|
| `MEALIE_URL`, `MEALIE_TOKEN` | required | |
| `GROCY_URL`, `GROCY_API_KEY` | required | |
| `TZ` | required | Decides which local day a cook belongs to, such as `America/New_York` |
| `DRY_RUN` | `true` | Only `false` allows changes to Grocy |
| `POLL_INTERVAL_SECONDS` | `600` | |
| `START_AFTER_CREATED_AT` | required at first | Only cooks logged after this time are handled, such as `2026-12-26T00:00:00Z`. Optional once a first cook has been handled |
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
