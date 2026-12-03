package store

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"nexuscity/internal/checkpoint"
	"nexuscity/internal/city"
	"nexuscity/internal/sim"
)

func TestCheckpointStore(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	cp := s.Checkpoints()
	v := sim.CodeVersion()

	// A real checkpoint round-trips through the table.
	c := city.Generate(8)
	e := sim.New(c)
	e.StepN(1800)
	blob, h, err := checkpoint.Encode(e, nil, "run-x")
	if err != nil {
		t.Fatal(err)
	}
	if err := cp.Save(ctx, h, blob); err != nil {
		t.Fatal(err)
	}
	got, err := cp.Load(ctx, v, 8, 1800)
	if err != nil || !bytes.Equal(got, blob) {
		t.Fatalf("load: %v (equal=%v)", err, bytes.Equal(got, blob))
	}
	if r := checkpoint.Latest(ctx, cp, c, 5000, nil); r == nil || r.Tick != 1800 || r.Engine.StateHash() != e.StateHash() {
		t.Fatal("restoring from the PostGIS store failed")
	}
	if _, err := cp.Load(ctx, v, 8, 1); !errors.Is(err, checkpoint.ErrNotFound) {
		t.Fatalf("missing: got %v, want ErrNotFound", err)
	}
	// Saving the same key again replaces it.
	if err := cp.Save(ctx, h, append(bytes.Clone(blob), 0)); err != nil {
		t.Fatal(err)
	}

	for _, tk := range []int64{3600, 7200, 10800} {
		_ = cp.Save(ctx, checkpoint.Header{SimVersion: v, Seed: 8, Tick: tk, PayloadSHA256: "x"}, []byte{1})
	}
	_ = cp.Save(ctx, checkpoint.Header{SimVersion: "sim-old", Seed: 8, Tick: 3600, PayloadSHA256: "x"}, []byte{1})
	ticks, err := cp.Ticks(ctx, v, 8, 8000)
	if err != nil || len(ticks) != 3 || ticks[0] != 7200 || ticks[2] != 1800 {
		t.Fatalf("ticks <= 8000 newest first: %v %v", ticks, err)
	}
	n, err := cp.Prune(ctx, v, 2)
	if err != nil || n != 3 { // the other version, plus ticks 1800 and 3600
		t.Fatalf("prune removed %d (%v), want 3", n, err)
	}
	ticks, _ = cp.Ticks(ctx, v, 8, 1<<62)
	if len(ticks) != 2 || ticks[0] != 10800 || ticks[1] != 7200 {
		t.Fatalf("after prune: %v", ticks)
	}
}
