-- +goose Up
-- +goose StatementBegin

ALTER TABLE public."pq_registrations" ADD COLUMN target_index BIGINT NULL;
ALTER TABLE public."pq_registration_txs" ADD COLUMN target_index BIGINT NULL;

CREATE INDEX IF NOT EXISTS "pq_registrations_target_index_idx"
    ON public."pq_registrations" ("target_index" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_target_index_idx"
    ON public."pq_registration_txs" ("target_index" ASC);

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
SELECT 'NOT SUPPORTED';
-- +goose StatementEnd
