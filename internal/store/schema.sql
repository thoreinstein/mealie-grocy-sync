-- How an ingredient of a Mealie recipe maps to a Grocy product.
CREATE TABLE IF NOT EXISTS ingredient_mappings (
    id               INTEGER PRIMARY KEY,
    mealie_food_id   TEXT NOT NULL,
    mealie_food_name TEXT NOT NULL,
    mealie_unit_id   TEXT,
    grocy_product_id INTEGER,
    -- Grocy stock units in one Mealie unit.
    factor           REAL,
    is_tracked       INTEGER NOT NULL DEFAULT 1
) STRICT;

-- SQLite treats NULLs as distinct, so a plain unique constraint would accept
-- the same food without a unit twice.
CREATE UNIQUE INDEX IF NOT EXISTS ingredient_mappings_food_unit
    ON ingredient_mappings (mealie_food_id, COALESCE(mealie_unit_id, ''));

-- Every timeline event that has been handled. One cook can have two events,
-- an automatic one and a cook note, so recipe and day are not unique here.
CREATE TABLE IF NOT EXISTS processed_events (
    mealie_event_id  TEXT PRIMARY KEY,
    recipe_id        TEXT NOT NULL,
    local_date       TEXT NOT NULL,
    event_created_at TEXT NOT NULL,
    -- 1 for an event from the nightly meal plan job, which logs planned recipes
    -- whether or not they were cooked.
    automatic        INTEGER NOT NULL,
    processed_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

CREATE INDEX IF NOT EXISTS processed_events_recipe_date
    ON processed_events (recipe_id, local_date);

-- Cooks and ingredient lines that a person has to settle.
CREATE TABLE IF NOT EXISTS review_queue (
    id              INTEGER PRIMARY KEY,
    mealie_event_id TEXT NOT NULL,
    recipe_id       TEXT NOT NULL,
    recipe_slug     TEXT NOT NULL,
    event_timestamp TEXT NOT NULL,
    -- NULL when the whole cook needs review.
    ingredient_line TEXT,
    quantity        REAL,
    -- What a mapping for the line needs. NULL when the line has none.
    mealie_food_id  TEXT,
    mealie_unit_id  TEXT,
    reason          TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'needs_review',
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

-- One row per ingredient deducted from Grocy. The row is written as pending
-- before the call to Grocy. A row that is still pending after a restart may or
-- may not have reached Grocy, so it must not be retried blindly.
CREATE TABLE IF NOT EXISTS deduction_log (
    id                   INTEGER PRIMARY KEY,
    mealie_event_id      TEXT NOT NULL,
    recipe_id            TEXT NOT NULL,
    local_date           TEXT NOT NULL,
    -- NULL when a person deducted it for a line or cook without a food.
    mealie_food_id       TEXT,
    grocy_product_id     INTEGER NOT NULL,
    amount               REAL NOT NULL,
    status               TEXT NOT NULL DEFAULT 'pending',
    grocy_transaction_id TEXT,
    created_at           TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

CREATE INDEX IF NOT EXISTS deduction_log_recipe_date
    ON deduction_log (recipe_id, local_date);
