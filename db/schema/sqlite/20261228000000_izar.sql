-- +goose Up
-- +goose StatementBegin

ALTER TABLE "validators" ADD COLUMN "vrf_root" BLOB NULL;
ALTER TABLE "validators" ADD COLUMN "max_effective_balance" BIGINT NULL;

CREATE TABLE IF NOT EXISTS "pq_registrations" (
    slot_number BIGINT NOT NULL,
    slot_root BLOB NOT NULL,
    slot_index INT NOT NULL,
    orphaned bool NOT NULL DEFAULT FALSE,
    fork_id BIGINT NOT NULL DEFAULT 0,
    builder bool NOT NULL DEFAULT FALSE,
    source_address BLOB NOT NULL,
    public_key BLOB NOT NULL,
    owner_index BIGINT NULL,
    pq_data BLOB NOT NULL,
    tx_hash BLOB NULL,
    block_number BIGINT NOT NULL DEFAULT 0,
    result smallint NOT NULL DEFAULT 0,
    sweep_threshold INT NOT NULL DEFAULT 0,
    target_index BIGINT NULL,
    CONSTRAINT pq_registrations_pkey PRIMARY KEY (slot_root, builder, slot_index)
);

CREATE TABLE IF NOT EXISTS "pq_registration_txs" (
    block_number BIGINT NOT NULL,
    block_index INT NOT NULL,
    block_time BIGINT NOT NULL,
    block_root BLOB NOT NULL,
    fork_id BIGINT NOT NULL DEFAULT 0,
    builder bool NOT NULL DEFAULT FALSE,
    source_address BLOB NOT NULL,
    public_key BLOB NOT NULL,
    owner_index BIGINT NULL,
    pq_data BLOB NOT NULL,
    fee BIGINT NULL,
    tx_hash BLOB NULL,
    tx_sender BLOB NOT NULL,
    tx_target BLOB NOT NULL,
    dequeue_block BIGINT NOT NULL,
    sweep_threshold INT NOT NULL DEFAULT 0,
    target_index BIGINT NULL,
    CONSTRAINT pq_registration_txs_pkey PRIMARY KEY (block_root, block_index)
);

CREATE INDEX IF NOT EXISTS "pq_registrations_slot_number_idx"
    ON "pq_registrations" ("builder", "slot_number" ASC);
CREATE INDEX IF NOT EXISTS "pq_registrations_public_key_idx"
    ON "pq_registrations" ("public_key" ASC);
CREATE INDEX IF NOT EXISTS "pq_registrations_source_addr_idx"
    ON "pq_registrations" ("source_address" ASC);
CREATE INDEX IF NOT EXISTS "pq_registrations_owner_index_idx"
    ON "pq_registrations" ("owner_index" ASC);
CREATE INDEX IF NOT EXISTS "pq_registrations_target_index_idx"
    ON "pq_registrations" ("target_index" ASC);
CREATE INDEX IF NOT EXISTS "pq_registrations_block_number_idx"
    ON "pq_registrations" ("block_number" ASC);
CREATE INDEX IF NOT EXISTS "pq_registrations_tx_hash_idx"
    ON "pq_registrations" ("tx_hash" ASC);
CREATE INDEX IF NOT EXISTS "pq_registrations_fork_idx"
    ON "pq_registrations" ("fork_id" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_block_number_idx"
    ON "pq_registration_txs" ("builder", "block_number" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_public_key_idx"
    ON "pq_registration_txs" ("public_key" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_source_addr_idx"
    ON "pq_registration_txs" ("source_address" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_owner_index_idx"
    ON "pq_registration_txs" ("owner_index" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_target_index_idx"
    ON "pq_registration_txs" ("target_index" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_tx_hash_idx"
    ON "pq_registration_txs" ("tx_hash" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_fork_idx"
    ON "pq_registration_txs" ("fork_id" ASC);
CREATE INDEX IF NOT EXISTS "pq_registration_txs_dequeue_block_idx"
    ON "pq_registration_txs" ("dequeue_block" ASC);

DELETE FROM "unfinalized_duties";

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
SELECT 'NOT SUPPORTED';
-- +goose StatementEnd
