package scenario

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"nexuscity/internal/checkpoint"
	"nexuscity/internal/sim"
)

// A scenario that uses checkpoints must produce exactly what a full replay
// from the seed produces: the same result hash and the same telemetry
// history handed to the forecast models. This holds when the store is cold,
// warm, partly corrupt, or holds checkpoints from another build.
func TestRunWithCheckpointsMatchesFullReplay(t *testing.T) {
	base, interval := int64(26*3600), int64(6*3600)
	if testing.Short() {
		base, interval = 7*3600+600, 3*3600
	}
	ctx := context.Background()
	spec := Spec{Kind: RoadClosure, Seed: 42, BaseTick: base, DurationMin: 30, Params: Params{RoadIDs: []string{"R102"}}}

	full, fullBranches, err := Run(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantBranches := branchesJSON(t, fullBranches)
	newest := base / interval * interval

	st := checkpoint.Dir{Root: t.TempDir()}
	var logs []string
	opt := Options{Checkpoints: st, IntervalTicks: interval, RunID: "test", Logf: func(f string, a ...any) { logs = append(logs, f) }}
	check := func(name string, wantFrom int64, wantWritten int) {
		t.Helper()
		res, br, err := RunWith(ctx, spec, nil, opt)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.ResultHash != full.ResultHash {
			t.Errorf("%s: result hash %s, full replay gave %s", name, res.ResultHash, full.ResultHash)
		}
		if got := branchesJSON(t, br); !bytes.Equal(got, wantBranches) {
			t.Errorf("%s: forecast history differs from the full replay", name)
		}
		if res.RestoredFromTick != wantFrom || res.CheckpointsWritten != wantWritten {
			t.Errorf("%s: restored from %d and wrote %d, want %d and %d", name, res.RestoredFromTick, res.CheckpointsWritten, wantFrom, wantWritten)
		}
	}

	// Cold store: full replay, writing a checkpoint at every boundary.
	check("cold", 0, int(newest/interval))
	// Warm: restore the newest checkpoint, replay only the rest.
	check("warm", newest, 0)

	// Corrupt the newest checkpoint: fall back to the one before and
	// re-write the corrupt one on the way.
	p := filepath.Join(st.Root, sim.CodeVersion(), "42", strconv.FormatInt(newest, 10)+".ckpt")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 0xff
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	logs = nil
	check("corrupt newest", newest-interval, 1)
	if len(logs) == 0 {
		t.Error("the corrupt checkpoint was not logged")
	}
	check("healed", newest, 0)

	// A checkpoint from another simulation build, filed under this build's
	// key, is rejected by its header.
	good, _ := os.ReadFile(p)
	forged := bytes.Replace(good, []byte(sim.CodeVersion()), []byte("sim-0123456789abcdef"), 1)
	if err := os.WriteFile(p, forged, 0o644); err != nil {
		t.Fatal(err)
	}
	check("version mismatch", newest-interval, 1)
}

func branchesJSON(t *testing.T, b *Branches) []byte {
	t.Helper()
	out, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
