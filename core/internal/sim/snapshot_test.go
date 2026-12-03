package sim

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"nexuscity/internal/city"
	"nexuscity/internal/srcdigest"
)

// Adding a field to Engine without deciding whether a snapshot stores it
// would silently break restores; this test makes that decision mandatory.
func TestSnapshotCoversEveryEngineField(t *testing.T) {
	known := map[string]bool{}
	for _, f := range append(slices.Clone(serializedFields), derivedFields...) {
		if known[f] {
			t.Errorf("field %s is listed twice", f)
		}
		known[f] = true
	}
	typ := reflect.TypeFor[Engine]()
	for i := range typ.NumField() {
		if name := typ.Field(i).Name; !known[name] {
			t.Errorf("Engine.%s is neither serialized nor derived: add it to the snapshot (snapshot.go) or to derivedFields", name)
		}
		delete(known, typ.Field(i).Name)
	}
	for f := range known {
		t.Errorf("listed field %s does not exist on Engine", f)
	}
}

func snap(t *testing.T, e *Engine) []byte {
	t.Helper()
	b, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func restore(t *testing.T, c *city.City, b []byte) *Engine {
	t.Helper()
	e, err := Restore(c, b)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A busy engine mid-minute, with undrained output queues, active alerts and
// incidents, and every kind of intervention applied.
func busyEngine(t *testing.T) (*city.City, *Engine) {
	c := city.Generate(3)
	e := New(c)
	e.StepN(2*3600 + 1817) // 07:30:17 on a weekday: rush hour, mid-minute
	if err := e.Apply(Intervention{ClosedRoads: []int{4, 9}, DemandFactor: 1.2, SignalPolicy: SignalAdaptive,
		Emission: map[int]float64{industrialDistrict(c): 3}, TempDeltaC: 4}); err != nil {
		t.Fatal(err)
	}
	e.StepN(600 + 23)
	if len(e.outTelem) == 0 || len(e.outEvents) == 0 || len(e.vehicles) == 0 || e.acc.steps == 0 {
		t.Fatalf("test engine is not busy enough: telem=%d events=%d vehicles=%d acc=%d",
			len(e.outTelem), len(e.outEvents), len(e.vehicles), e.acc.steps)
	}
	return c, e
}

func industrialDistrict(c *city.City) int {
	for _, d := range c.Districts {
		if d.Type == city.Industrial {
			return d.Index
		}
	}
	return 0
}

func TestSnapshotRoundTripBytes(t *testing.T) {
	c, e := busyEngine(t)
	a := snap(t, e)
	r := restore(t, c, a)
	if b := snap(t, r); !bytes.Equal(a, b) {
		t.Fatalf("serialize -> deserialize -> serialize changed the bytes (%d vs %d)", len(a), len(b))
	}
	if r.StateHash() != e.StateHash() {
		t.Fatal("restored engine has a different state hash")
	}
	// The restored engine must also behave the same from here on.
	e.StepN(1800)
	r.StepN(1800)
	if !bytes.Equal(snap(t, e), snap(t, r)) || e.StateHash() != r.StateHash() {
		t.Fatal("restored engine diverged from the original after 30 more minutes")
	}
	if !reflect.DeepEqual(drainJSON(t, e), drainJSON(t, r)) {
		t.Fatal("restored engine emitted different telemetry or events")
	}
}

// drainJSON returns the queued output as it would be published.
func drainJSON(t *testing.T, e *Engine) [2]string {
	t.Helper()
	tel, err := json.Marshal(e.DrainTelemetry())
	if err != nil {
		t.Fatal(err)
	}
	ev, err := json.Marshal(e.DrainEvents())
	if err != nil {
		t.Fatal(err)
	}
	return [2]string{string(tel), string(ev)}
}

// The core checkpoint property: restoring the snapshot at or before T and
// replaying to T gives exactly the state that a full replay from the seed
// reaches at T. Full snapshot bytes are compared, not just StateHash,
// because StateHash does not cover the random number generators.
func TestRestoreThenReplayMatchesFullReplay(t *testing.T) {
	horizon, interval := int64(30*3600), int64(3*3600)
	if testing.Short() {
		horizon = 8 * 3600
	}
	// Output is drained on the same absolute ticks in both runs (as a
	// scenario replay does), so pending queues are part of what is checked.
	step := func(e *Engine, to int64) {
		for e.Tick < to {
			e.Step()
			if e.Tick%3600 == 0 {
				e.DrainTelemetry()
				e.DrainEvents()
			}
		}
	}
	for _, seed := range []int64{1, 42, 2026} {
		c := city.Generate(seed)
		rng := rand.New(rand.NewPCG(uint64(seed), 99))
		targets := map[int64]bool{}
		for len(targets) < 4 {
			targets[1+rng.Int64N(horizon)] = true
		}
		ticks := make([]int64, 0, len(targets))
		for tk := range targets {
			ticks = append(ticks, tk)
		}
		slices.Sort(ticks)

		full := New(c)
		snaps := map[int64][]byte{0: snap(t, full)}
		type want struct {
			bytes []byte
			hash  string
		}
		wants := map[int64]want{}
		for _, tk := range ticks {
			for full.Tick < tk {
				next := min(tk, (full.Tick/interval+1)*interval)
				step(full, next)
				if full.Tick%interval == 0 {
					snaps[full.Tick] = snap(t, full)
				}
			}
			wants[tk] = want{snap(t, full), full.StateHash()}
		}

		for _, tk := range ticks {
			from := tk / interval * interval
			r := restore(t, c, snaps[from])
			step(r, tk)
			if r.StateHash() != wants[tk].hash {
				t.Errorf("seed %d: restore at %d + replay to %d: state hash differs from full replay", seed, from, tk)
			}
			if !bytes.Equal(snap(t, r), wants[tk].bytes) {
				t.Errorf("seed %d: restore at %d + replay to %d: snapshot bytes differ from full replay", seed, from, tk)
			}
		}
	}
}

func TestRestoreRejectsBadSnapshots(t *testing.T) {
	c, e := busyEngine(t)
	good := snap(t, e)
	var m map[string]any
	if err := json.Unmarshal(good, &m); err != nil {
		t.Fatal(err)
	}
	edit := func(f func(map[string]any)) []byte {
		var cp map[string]any
		_ = json.Unmarshal(good, &cp)
		f(cp)
		b, _ := json.Marshal(cp)
		return b
	}
	cases := map[string]struct {
		city *city.City
		data []byte
		want string
	}{
		"other seed":     {city.Generate(4), good, "seed"},
		"trailing data":  {c, append(slices.Clone(good), []byte(" {}")...), "trailing"},
		"truncated":      {c, good[:len(good)/2], "decode"},
		"unknown field":  {c, edit(func(m map[string]any) { m["surprise"] = 1 }), "unknown field"},
		"schema":         {c, edit(func(m map[string]any) { m["schema"] = SnapshotSchema + 1 }), "schema"},
		"wrong pm cells": {c, edit(func(m map[string]any) { m["pm"] = []float64{1, 2} }), "pm"},
	}
	for name, tc := range cases {
		if _, err := Restore(tc.city, tc.data); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got error %v, want one mentioning %q", name, err, tc.want)
		}
	}
}

func TestCodeVersion(t *testing.T) {
	v := CodeVersion()
	if !strings.HasPrefix(v, "sim-") || len(v) != 20 || v != CodeVersion() {
		t.Fatalf("unexpected code version %q", v)
	}
	lf := fstest.MapFS{"a.go": {Data: []byte("package a\n\nfunc F() {}\n")}, "a_test.go": {Data: []byte("x")}}
	crlf := fstest.MapFS{"a.go": {Data: []byte("package a\r\n\r\nfunc F() {}\r\n")}, "a_test.go": {Data: []byte("y")}}
	if srcdigest.Digest(lf) != srcdigest.Digest(crlf) {
		t.Fatal("line endings or test files changed the source digest")
	}
	changed := fstest.MapFS{"a.go": {Data: []byte("package a\n\nfunc G() {}\n")}}
	if srcdigest.Digest(lf) == srcdigest.Digest(changed) {
		t.Fatal("a code change did not change the source digest")
	}
}
