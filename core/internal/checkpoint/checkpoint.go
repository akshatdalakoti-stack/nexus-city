// Package checkpoint stores and restores simulation checkpoints: an engine
// snapshot plus the scenario's forecast history at the same tick, with a
// versioned header and a checksum. See docs/checkpointing.md.
package checkpoint

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"nexuscity/internal/city"
	"nexuscity/internal/events"
	"nexuscity/internal/sim"
)

// Schema is the layout version of the checkpoint file itself.
const Schema = 1

const magic = "NXCKPT"

// ErrNotFound is returned by Store.Load for a missing checkpoint.
var ErrNotFound = errors.New("checkpoint not found")

// Header describes a checkpoint. Its fields are checked before the payload
// is trusted.
type Header struct {
	Schema        int    `json:"schema"`
	SimVersion    string `json:"sim_version"`
	CityVersion   string `json:"city_version"`
	Seed          int64  `json:"seed"`
	Tick          int64  `json:"tick"`
	RunID         string `json:"run_id,omitempty"` // provenance only; not part of the key
	PayloadBytes  int    `json:"payload_bytes"`
	PayloadSHA256 string `json:"payload_sha256"` // of the uncompressed payload
}

type payload struct {
	Engine  json.RawMessage     `json:"engine"`
	History []*events.Telemetry `json:"history"`
}

// Encode serializes an engine and the forecast history that goes with it.
func Encode(e *sim.Engine, history []*events.Telemetry, runID string) ([]byte, Header, error) {
	snap, err := e.Snapshot()
	if err != nil {
		return nil, Header{}, err
	}
	body, err := json.Marshal(payload{Engine: snap, History: history})
	if err != nil {
		return nil, Header{}, err
	}
	sum := sha256.Sum256(body)
	h := Header{Schema: Schema, SimVersion: sim.CodeVersion(), CityVersion: e.City.Version, Seed: e.Seed, Tick: e.Tick,
		RunID: runID, PayloadBytes: len(body), PayloadSHA256: hex.EncodeToString(sum[:])}
	head, err := json.Marshal(h)
	if err != nil {
		return nil, Header{}, err
	}
	var buf bytes.Buffer
	buf.WriteString(magic + "\n")
	buf.Write(head)
	buf.WriteByte('\n')
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if _, err := zw.Write(body); err != nil {
		return nil, Header{}, err
	}
	if err := zw.Close(); err != nil {
		return nil, Header{}, err
	}
	return buf.Bytes(), h, nil
}

// ReadHeader parses and checks the header without decompressing the payload.
func ReadHeader(blob []byte) (Header, []byte, error) {
	r := bufio.NewReader(bytes.NewReader(blob))
	line, err := r.ReadString('\n')
	if err != nil || line != magic+"\n" {
		return Header{}, nil, errors.New("not a checkpoint (bad magic)")
	}
	headLine, err := r.ReadBytes('\n')
	if err != nil {
		return Header{}, nil, errors.New("truncated header")
	}
	var h Header
	if err := json.Unmarshal(headLine, &h); err != nil {
		return Header{}, nil, fmt.Errorf("header: %w", err)
	}
	rest := blob[len(line)+len(headLine):]
	return h, rest, nil
}

// Decode verifies a checkpoint and restores it. It rejects a checkpoint from
// another simulation build, schema, seed or tick, and one whose payload does
// not match its checksum.
func Decode(c *city.City, blob []byte, seed, tick int64) (*sim.Engine, []*events.Telemetry, Header, error) {
	h, rest, err := ReadHeader(blob)
	if err != nil {
		return nil, nil, h, err
	}
	switch {
	case h.Schema != Schema:
		return nil, nil, h, fmt.Errorf("checkpoint schema %d, this build reads %d", h.Schema, Schema)
	case h.SimVersion != sim.CodeVersion():
		return nil, nil, h, fmt.Errorf("checkpoint from simulation build %s, this build is %s", h.SimVersion, sim.CodeVersion())
	case h.CityVersion != c.Version:
		return nil, nil, h, fmt.Errorf("checkpoint for city generator %s, city is %s", h.CityVersion, c.Version)
	case h.Seed != seed || h.Tick != tick:
		return nil, nil, h, fmt.Errorf("checkpoint header says seed %d tick %d, expected seed %d tick %d", h.Seed, h.Tick, seed, tick)
	}
	zr, err := gzip.NewReader(bytes.NewReader(rest))
	if err != nil {
		return nil, nil, h, fmt.Errorf("payload: %w", err)
	}
	body, err := io.ReadAll(io.LimitReader(zr, int64(h.PayloadBytes)+1))
	if err != nil {
		return nil, nil, h, fmt.Errorf("payload: %w", err)
	}
	if len(body) != h.PayloadBytes {
		return nil, nil, h, fmt.Errorf("payload is %d bytes, header says %d", len(body), h.PayloadBytes)
	}
	if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != h.PayloadSHA256 {
		return nil, nil, h, errors.New("payload checksum mismatch")
	}
	var p payload
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return nil, nil, h, fmt.Errorf("payload: %w", err)
	}
	e, err := sim.Restore(c, p.Engine)
	if err != nil {
		return nil, nil, h, err
	}
	if e.Tick != tick {
		return nil, nil, h, fmt.Errorf("snapshot is at tick %d, header says %d", e.Tick, tick)
	}
	return e, p.History, h, nil
}

// Store keeps checkpoints keyed by (simulation version, seed, tick).
type Store interface {
	// Ticks lists stored ticks <= maxTick for a version and seed, newest first.
	Ticks(ctx context.Context, simVersion string, seed, maxTick int64) ([]int64, error)
	// Load returns a checkpoint, or ErrNotFound.
	Load(ctx context.Context, simVersion string, seed, tick int64) ([]byte, error)
	// Save writes a checkpoint atomically, replacing any with the same key.
	Save(ctx context.Context, h Header, blob []byte) error
	// Prune deletes checkpoints of other versions and keeps at most
	// maxPerSeed (newest ticks) per seed; maxPerSeed <= 0 keeps all.
	Prune(ctx context.Context, keepVersion string, maxPerSeed int) (int, error)
}

// Restored is an engine rebuilt from the newest usable checkpoint.
type Restored struct {
	Engine  *sim.Engine
	History []*events.Telemetry
	Tick    int64
}

// Latest restores the newest checkpoint at or before maxTick that passes
// every check. Checkpoints that fail are logged and skipped, falling back
// to older ones. It returns nil (and no error) when none is usable, in which
// case the caller replays from the seed.
func Latest(ctx context.Context, st Store, c *city.City, maxTick int64, logf func(string, ...any)) *Restored {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	ticks, err := st.Ticks(ctx, sim.CodeVersion(), c.Seed, maxTick)
	if err != nil {
		logf("checkpoint listing failed, replaying from the seed: %v", err)
		return nil
	}
	for _, tick := range ticks {
		blob, err := st.Load(ctx, sim.CodeVersion(), c.Seed, tick)
		if err != nil {
			logf("checkpoint seed %d tick %d unreadable, trying an older one: %v", c.Seed, tick, err)
			continue
		}
		e, hist, _, err := Decode(c, blob, c.Seed, tick)
		if err != nil {
			logf("checkpoint seed %d tick %d rejected, trying an older one: %v", c.Seed, tick, err)
			continue
		}
		return &Restored{Engine: e, History: hist, Tick: tick}
	}
	return nil
}
