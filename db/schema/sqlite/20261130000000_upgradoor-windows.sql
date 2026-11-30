-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS "upgradoor_windows" (
    "lease" TEXT NOT NULL,
    "host" TEXT NOT NULL,
    "validators" TEXT NOT NULL,
    "from_slot" BIGINT NOT NULL,
    "to_slot" BIGINT NOT NULL,
    "work" TEXT NOT NULL,
    "failed" BOOLEAN NOT NULL DEFAULT FALSE,
    CONSTRAINT "upgradoor_windows_pkey" PRIMARY KEY ("lease")
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS "upgradoor_windows";
-- +goose StatementEnd
