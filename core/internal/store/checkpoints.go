package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"nexuscity/internal/checkpoint"
)

// Checkpoints is the PostGIS-backed checkpoint store shared by all scenario
// workers. It survives workers scaling to zero.
type Checkpoints struct{ s *Store }

// Checkpoints returns the checkpoint store backed by this database.
func (s *Store) Checkpoints() Checkpoints { return Checkpoints{s} }

var _ checkpoint.Store = Checkpoints{}

func (c Checkpoints) Ticks(ctx context.Context, version string, seed, maxTick int64) ([]int64, error) {
	rows, err := c.s.Pool.Query(ctx, `SELECT tick FROM sim_checkpoints
		WHERE sim_version = $1 AND seed = $2 AND tick <= $3 ORDER BY tick DESC`, version, seed, maxTick)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (c Checkpoints) Load(ctx context.Context, version string, seed, tick int64) ([]byte, error) {
	var data []byte
	err := c.s.Pool.QueryRow(ctx, `SELECT data FROM sim_checkpoints WHERE sim_version = $1 AND seed = $2 AND tick = $3`,
		version, seed, tick).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, checkpoint.ErrNotFound
	}
	return data, err
}

// Save is a single-row upsert, so a reader never sees a partial checkpoint.
func (c Checkpoints) Save(ctx context.Context, h checkpoint.Header, blob []byte) error {
	_, err := c.s.Pool.Exec(ctx, `INSERT INTO sim_checkpoints (sim_version, seed, tick, run_id, size_bytes, payload_sha256, data)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7)
		ON CONFLICT (sim_version, seed, tick) DO UPDATE SET run_id = EXCLUDED.run_id, size_bytes = EXCLUDED.size_bytes,
			payload_sha256 = EXCLUDED.payload_sha256, data = EXCLUDED.data, created_at = now()`,
		h.SimVersion, h.Seed, h.Tick, h.RunID, len(blob), h.PayloadSHA256, blob)
	return err
}

// Prune deletes checkpoints from other simulation builds (they can never be
// used again) and keeps at most maxPerSeed of the newest ticks per seed.
func (c Checkpoints) Prune(ctx context.Context, keepVersion string, maxPerSeed int) (int, error) {
	tag, err := c.s.Pool.Exec(ctx, `DELETE FROM sim_checkpoints WHERE sim_version <> $1`, keepVersion)
	if err != nil {
		return 0, err
	}
	n := int(tag.RowsAffected())
	if maxPerSeed > 0 {
		tag, err = c.s.Pool.Exec(ctx, `DELETE FROM sim_checkpoints c USING (
				SELECT sim_version, seed, tick, row_number() OVER (PARTITION BY sim_version, seed ORDER BY tick DESC) AS rn
				FROM sim_checkpoints WHERE sim_version = $1) r
			WHERE c.sim_version = r.sim_version AND c.seed = r.seed AND c.tick = r.tick AND r.rn > $2`, keepVersion, maxPerSeed)
		if err != nil {
			return n, err
		}
		n += int(tag.RowsAffected())
	}
	return n, nil
}
