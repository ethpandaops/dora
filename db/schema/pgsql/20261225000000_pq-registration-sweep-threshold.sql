-- +goose Up
-- +goose StatementBegin

ALTER TABLE public."pq_registrations" ADD COLUMN sweep_threshold INT NOT NULL DEFAULT 0;
ALTER TABLE public."pq_registration_txs" ADD COLUMN sweep_threshold INT NOT NULL DEFAULT 0;

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
SELECT 'NOT SUPPORTED';
-- +goose StatementEnd
