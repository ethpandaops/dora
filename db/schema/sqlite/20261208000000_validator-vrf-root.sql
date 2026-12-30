-- +goose Up
-- +goose StatementBegin

ALTER TABLE "validators"
ADD "vrf_root" BLOB NULL;

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
SELECT 'NOT SUPPORTED';
-- +goose StatementEnd
