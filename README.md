# mealie-grocy-sync

Deducts the ingredients of cooked Mealie recipes from Grocy stock.

The service polls Mealie for new cooks and serves an API on port 8080.
A cook that needs no review is deducted from Grocy, or only logged when
`DRY_RUN` is `true`.

## Which cooks need review

A recipe counts at most once per local day.

- A cook note that mentions a change of batch size goes to `review_queue`.
- So does one that mentions a substitution, unless it names only untracked
  ingredients of the recipe or the recipe has no tracked ones.
- Any other cook note is ready to deduct.
- Mealie's "I Made This" button counts as a cook note, even without any text.
- The nightly meal plan job logs planned recipes whether or not they were
  cooked. Its events count as cooks after 24 hours, unless a cook note covers the
  same recipe and day by then. If a note covers the day before or after instead,
  the event goes to `review_queue`. A planned recipe that was not cooked is
  deducted too, so undo it. A note written after the deduction is ignored.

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
ever repeated by itself. A cook handled in a dry run is not deducted later.

## API

Anyone who can reach the port can use it, so keep it on a private network.
Changes sent by a web page on another site are refused. Requests and answers are
JSON, and an error has an `error` message.

| Request | |
|---|---|
| `GET /health` | Whether the database works, and when the last poll succeeded |
| `GET /review` | The open items of `review_queue`, with the Mealie IDs a mapping needs |
| `POST /review/{id}/resolve` | Closes an item. `action` is `dismiss`, `mark_resolved`, `deduct` or `consume` |
| `POST /mappings` | Creates or replaces the mapping of a food and unit |
| `POST /deductions/{id}/undo` | Puts a deduction back, by its ID in `deduction_log` |

`deduct` is for an item that is a whole cook. It deducts the recipe as written,
and ingredients it cannot deduct become items of their own.

`consume` also needs a `grocy_product_id` and an `amount` in stock units, and
answers with a `deduction_id`. If Grocy does not confirm it, the item stays open
with the new reason.

In a dry run, `deduct`, `consume` and undoing are refused.

A mapping applies to later cooks. It does not settle items already in review.
Leave `mealie_unit_id` out for lines without a unit. `mealie_food_name` is
needed only for a food that has no mapping yet.

```sh
curl localhost:8080/mappings -d '{"mealie_food_id": "...", "mealie_unit_id": "...", "grocy_product_id": 7, "factor": 0.25}'
curl localhost:8080/mappings -d '{"mealie_food_id": "...", "is_tracked": false}'
curl localhost:8080/review/1/resolve -d '{"action": "consume", "grocy_product_id": 7, "amount": 0.5}'
```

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
