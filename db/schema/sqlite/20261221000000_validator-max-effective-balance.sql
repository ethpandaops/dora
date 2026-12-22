-- +goose Up
-- +goose StatementBegin

ALTER TABLE "validators"
ADD "max_effective_balance" BIGINT NULL;

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
SELECT 'NOT SUPPORTED';
-- +goose StatementEnd
