-- +goose Up
-- +goose StatementBegin
ALTER TABLE "el_accounts" ADD COLUMN "delegation" BLOB NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE "el_accounts" DROP COLUMN "delegation";
-- +goose StatementEnd
