package checkpoint

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nexuscity/internal/city"
	"nexuscity/internal/events"
	"nexuscity/internal/sim"
)

// run returns an engine stepped to each tick in ticks, with the 5-minute
// telemetry history a scenario would keep.
func run(t *testing.T, seed int64, ticks ...int64) (*city.City, map[int64][]byte) {
	t.Helper()
	c := city.Generate(seed)
	e := sim.New(c)
	var hist []*events.Telemetry
	out := map[int64][]byte{}
	for _, tk := range ticks {
		e.StepN(int(tk - e.Tick))
		for _, tel := range e.DrainTelemetry() {
			if tel.Tick%300 == 0 {
				hist = append(hist, tel)
			}
		}
		e.DrainEvents()
		blob, _, err := Encode(e, hist, "run-1")
		if err != nil {
			t.Fatal(err)
		}
		out[tk] = blob
	}
	return c, out
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	c, blobs := run(t, 5, 7200)
	e, hist, h, err := Decode(c, blobs[7200], 5, 7200)
	if err != nil {
		t.Fatal(err)
	}
	if h.Seed != 5 || h.Tick != 7200 || h.SimVersion != sim.CodeVersion() || h.RunID != "run-1" || h.Schema != Schema {
		t.Fatalf("unexpected header %+v", h)
	}
	if len(hist) != 25 { // ticks 0, 300, ..., 7200
		t.Fatalf("history has %d samples, want 25", len(hist))
	}
	again, _, err := Encode(e, hist, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	h1, rest1, _ := ReadHeader(blobs[7200])
	h2, _, _ := ReadHeader(again)
	if h1 != h2 || len(rest1) == 0 {
		t.Fatalf("re-encoding changed the header or payload checksum:\n%+v\n%+v", h1, h2)
	}
}

func TestDecodeRejectsBadCheckpoints(t *testing.T) {
	c, blobs := run(t, 5, 3600)
	good := blobs[3600]
	flip := func(i int) []byte {
		b := bytes.Clone(good)
		b[i] ^= 0x40
		return b
	}
	header := func(f func(*Header)) []byte {
		h, rest, _ := ReadHeader(good)
		f(&h)
		head, _ := json.Marshal(h)
		return append(append([]byte(magic+"\n"), append(head, '\n')...), rest...)
	}
	cases := map[string]struct {
		blob       []byte
		seed, tick int64
		want       string
	}{
		"flipped payload byte": {flip(len(good) - 40), 5, 3600, ""},
		"truncated":            {good[:len(good)*2/3], 5, 3600, ""},
		"empty":                {nil, 5, 3600, "magic"},
		"older sim build":      {header(func(h *Header) { h.SimVersion = "sim-0000000000000000" }), 5, 3600, "simulation build"},
		"newer schema":         {header(func(h *Header) { h.Schema = Schema + 1 }), 5, 3600, "schema"},
		"checksum mismatch":    {header(func(h *Header) { h.PayloadSHA256 = strings.Repeat("0", 64) }), 5, 3600, "checksum"},
		"header/key mismatch":  {good, 5, 7200, "expected seed 5 tick 7200"},
	}
	for name, tc := range cases {
		_, _, _, err := Decode(c, tc.blob, tc.seed, tc.tick)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error mentioning %q", name, err, tc.want)
		}
	}
}

func TestDirStore(t *testing.T) {
	ctx := context.Background()
	d := Dir{Root: t.TempDir()}
	v := sim.CodeVersion()
	for _, tk := range []int64{3600, 7200, 10800} {
		if err := d.Save(ctx, Header{SimVersion: v, Seed: 9, Tick: tk}, []byte{byte(tk / 3600)}); err != nil {
			t.Fatal(err)
		}
	}
	_ = d.Save(ctx, Header{SimVersion: "sim-old", Seed: 9, Tick: 3600}, []byte{1})
	ticks, _ := d.Ticks(ctx, v, 9, 8000)
	if len(ticks) != 2 || ticks[0] != 7200 || ticks[1] != 3600 {
		t.Fatalf("ticks <= 8000 newest first: got %v", ticks)
	}
	if b, err := d.Load(ctx, v, 9, 7200); err != nil || !bytes.Equal(b, []byte{2}) {
		t.Fatalf("load: %v %v", b, err)
	}
	if _, err := d.Load(ctx, v, 9, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing checkpoint: got %v, want ErrNotFound", err)
	}
	n, err := d.Prune(ctx, v, 2)
	if err != nil || n != 2 { // the old version's file and the oldest tick
		t.Fatalf("prune removed %d (%v), want 2", n, err)
	}
	ticks, _ = d.Ticks(ctx, v, 9, 1<<62)
	if len(ticks) != 2 || ticks[1] != 7200 {
		t.Fatalf("after prune: %v", ticks)
	}
	if _, err := os.Stat(filepath.Join(d.Root, "sim-old")); !os.IsNotExist(err) {
		t.Fatal("old version directory survived pruning")
	}
	leftovers, _ := filepath.Glob(filepath.Join(d.Root, v, "9", ".tmp-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}

func TestLatestFallsBackPastBadCheckpoints(t *testing.T) {
	ctx := context.Background()
	c, blobs := run(t, 6, 3600, 7200, 10800)
	d := Dir{Root: t.TempDir()}
	for _, b := range blobs {
		h, _, _ := ReadHeader(b)
		if err := d.Save(ctx, h, b); err != nil {
			t.Fatal(err)
		}
	}
	var logged []string
	logf := func(f string, a ...any) { logged = append(logged, f) }

	if r := Latest(ctx, d, c, 9000, logf); r == nil || r.Tick != 7200 {
		t.Fatalf("newest at or before 9000 should be 7200, got %+v", r)
	}
	// Corrupt the newest one: the next older checkpoint is used instead.
	p := d.path(sim.CodeVersion(), 6, 10800)
	b, _ := os.ReadFile(p)
	b[len(b)-30] ^= 0xff
	_ = os.WriteFile(p, b, 0o644)
	r := Latest(ctx, d, c, 1<<62, logf)
	if r == nil || r.Tick != 7200 || len(logged) == 0 {
		t.Fatalf("corrupt newest checkpoint: got %+v, logs %v", r, logged)
	}
	// Truncate the rest too: nothing usable, so the caller replays from the seed.
	for _, tk := range []int64{3600, 7200} {
		_ = os.WriteFile(d.path(sim.CodeVersion(), 6, tk), []byte(magic+"\n{"), 0o644)
	}
	if r := Latest(ctx, d, c, 1<<62, logf); r != nil {
		t.Fatalf("expected no usable checkpoint, got tick %d", r.Tick)
	}
}
