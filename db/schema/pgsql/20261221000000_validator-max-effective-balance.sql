-- +goose Up
-- +goose StatementBegin

ALTER TABLE public."validators"
ADD "max_effective_balance" bigint NULL;

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
SELECT 'NOT SUPPORTED';
-- +goose StatementEnd
