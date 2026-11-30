-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS public."upgradoor_windows" (
    "lease" TEXT NOT NULL,
    "val_start" bigint NOT NULL,
    "val_end" bigint NOT NULL,
    "host" TEXT NOT NULL,
    "from_slot" bigint NOT NULL,
    "to_slot" bigint NOT NULL,
    "work" TEXT NOT NULL,
    "failed" boolean NOT NULL DEFAULT FALSE,
    CONSTRAINT "upgradoor_windows_pkey" PRIMARY KEY ("lease", "val_start")
);

CREATE INDEX IF NOT EXISTS "upgradoor_windows_to_slot_idx"
    ON public."upgradoor_windows" ("to_slot" ASC);

CREATE INDEX IF NOT EXISTS "upgradoor_windows_val_idx"
    ON public."upgradoor_windows" ("val_start" ASC, "val_end" ASC);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS public."upgradoor_windows";
-- +goose StatementEnd
