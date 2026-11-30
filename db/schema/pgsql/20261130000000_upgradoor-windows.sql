-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS public."upgradoor_windows" (
    "lease" TEXT NOT NULL,
    "host" TEXT NOT NULL,
    "validators" TEXT NOT NULL,
    "from_slot" bigint NOT NULL,
    "to_slot" bigint NOT NULL,
    "work" TEXT NOT NULL,
    "failed" boolean NOT NULL DEFAULT FALSE,
    CONSTRAINT "upgradoor_windows_pkey" PRIMARY KEY ("lease")
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS public."upgradoor_windows";
-- +goose StatementEnd
