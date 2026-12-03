-- Simulation checkpoints (docs/checkpointing.md). The state after N steps
-- depends only on (seed, N), so the key is the simulation code version,
-- seed and tick; run_id only records which run wrote the checkpoint.
CREATE TABLE sim_checkpoints (
    sim_version    text        NOT NULL,
    seed           bigint      NOT NULL,
    tick           bigint      NOT NULL,
    run_id         text,
    size_bytes     integer     NOT NULL,
    payload_sha256 text        NOT NULL,
    data           bytea       NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (sim_version, seed, tick)
);
