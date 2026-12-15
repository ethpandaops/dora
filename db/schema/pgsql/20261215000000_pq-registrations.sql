-- +goose Up
-- +goose StatementBegin

CREATE TABLE IF NOT EXISTS public."pq_registrations" (
    slot_number BIGINT NOT NULL,
    slot_root bytea NOT NULL,
    slot_index INT NOT NULL,
    orphaned bool NOT NULL DEFAULT FALSE,
    fork_id BIGINT NOT NULL DEFAULT 0,
    builder bool NOT NULL DEFAULT FALSE,
    source_address bytea NOT NULL,
    public_key bytea NOT NULL,
    owner_index BIGINT NULL,
    pq_data bytea NOT NULL,
    tx_hash bytea NULL,
    block_number BIGINT NOT NULL DEFAULT 0,
    result smallint NOT NULL DEFAULT 0,
    CONSTRAINT pq_registrations_pkey PRIMARY KEY (slot_root, builder, slot_index)
);

CREATE INDEX IF NOT EXISTS "pq_registrations_slot_number_idx"
    ON public."pq_registrations" ("builder", "slot_number" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registrations_public_key_idx"
    ON public."pq_registrations" ("public_key" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registrations_source_addr_idx"
    ON public."pq_registrations" ("source_address" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registrations_owner_index_idx"
    ON public."pq_registrations" ("owner_index" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registrations_block_number_idx"
    ON public."pq_registrations" ("block_number" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registrations_tx_hash_idx"
    ON public."pq_registrations" ("tx_hash" ASC);
CREATE INDEX IF NOT EXISTS "pq_registrations_fork_idx"
    ON public."pq_registrations" ("fork_id" ASC NULLS FIRST);

CREATE TABLE IF NOT EXISTS public."pq_registration_txs" (
    block_number BIGINT NOT NULL,
    block_index INT NOT NULL,
    block_time BIGINT NOT NULL,
    block_root bytea NOT NULL,
    fork_id BIGINT NOT NULL DEFAULT 0,
    builder bool NOT NULL DEFAULT FALSE,
    source_address bytea NOT NULL,
    public_key bytea NOT NULL,
    owner_index BIGINT NULL,
    pq_data bytea NOT NULL,
    fee BIGINT NULL,
    tx_hash bytea NULL,
    tx_sender bytea NOT NULL,
    tx_target bytea NOT NULL,
    dequeue_block BIGINT NOT NULL,
    CONSTRAINT pq_registration_txs_pkey PRIMARY KEY (block_root, block_index)
);

CREATE INDEX IF NOT EXISTS "pq_registration_txs_block_number_idx"
    ON public."pq_registration_txs" ("builder", "block_number" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_public_key_idx"
    ON public."pq_registration_txs" ("public_key" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_source_addr_idx"
    ON public."pq_registration_txs" ("source_address" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_owner_index_idx"
    ON public."pq_registration_txs" ("owner_index" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_tx_hash_idx"
    ON public."pq_registration_txs" ("tx_hash" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_fork_idx"
    ON public."pq_registration_txs" ("fork_id" ASC NULLS FIRST);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_dequeue_block_idx"
    ON public."pq_registration_txs" ("dequeue_block" ASC NULLS FIRST);

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
SELECT 'NOT SUPPORTED';
-- +goose StatementEnd
