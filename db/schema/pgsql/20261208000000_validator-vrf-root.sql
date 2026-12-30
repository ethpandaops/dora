-- +goose Up
-- +goose StatementBegin

ALTER TABLE public."validators"
ADD "vrf_root" bytea NULL;

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
SELECT 'NOT SUPPORTED';
-- +goose StatementEnd
