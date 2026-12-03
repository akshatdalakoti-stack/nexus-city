package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nexuscity/internal/checkpoint"
	"nexuscity/internal/city"
	"nexuscity/internal/sim"
)

// TestBranchLatencyBenchmark measures what docs/benchmarks.md § 6 reports.
// It takes several minutes, so it only runs when asked:
//
//	NEXUS_BENCH=1 go test -run BranchLatency -v -timeout 60m ./internal/scenario
//
// Set NEXUS_BENCH_OUT to also write the numbers as JSON.
func TestBranchLatencyBenchmark(t *testing.T) {
	if os.Getenv("NEXUS_BENCH") == "" {
		t.Skip("set NEXUS_BENCH=1 to run the branch latency benchmark")
	}
	const interval = 6 * 3600
	days := []int64{1, 3, 7, 14, 30}
	ctx := context.Background()
	spec := func(base int64) Spec {
		return Spec{Kind: RoadClosure, Seed: 42, BaseTick: base, DurationMin: 120, Params: Params{RoadIDs: []string{"R102"}}}
	}
	type row struct {
		Day                         int64
		BeforeS, AtCkptS, WorstS    float64
		BeforeFF, AtCkptFF, WorstFF float64
		WorstFrom                   int64
	}
	rows := map[int64]*row{}
	hashes := map[int64]string{}

	// Before: replay from the seed (also gives the "no checkpoints" speed).
	for _, d := range days[:len(days)-1] {
		res, _, err := Run(spec(d*86400), nil)
		if err != nil {
			t.Fatal(err)
		}
		rows[d] = &row{Day: d, BeforeS: res.FastForwardS + res.RunS, BeforeFF: res.FastForwardS}
		hashes[d] = res.ResultHash
		t.Logf("before day %d: %.2f s (rebuild %.2f s)", d, res.FastForwardS+res.RunS, res.FastForwardS)
	}
	plain, _, err := Run(spec(30*86400), nil)
	if err != nil {
		t.Fatal(err)
	}
	rows[30] = &row{Day: 30, BeforeS: plain.FastForwardS + plain.RunS, BeforeFF: plain.FastForwardS}
	hashes[30] = plain.ResultHash
	t.Logf("before day 30: %.2f s (rebuild %.2f s)", plain.FastForwardS+plain.RunS, plain.FastForwardS)

	// Cold: the same 30-day branch, writing a checkpoint every 6 h on the
	// way. Comparing its rebuild time with the plain one gives the write
	// overhead on simulation speed.
	dir := t.TempDir()
	st := checkpoint.Dir{Root: dir}
	opt := Options{Checkpoints: st, IntervalTicks: interval}
	cold, _, err := RunWith(ctx, spec(30*86400), nil, opt)
	if err != nil {
		t.Fatal(err)
	}
	if cold.ResultHash != plain.ResultHash {
		t.Fatal("cold checkpointed run changed the result")
	}
	files, _ := filepath.Glob(filepath.Join(dir, sim.CodeVersion(), "42", "*.ckpt"))
	var sizes []int64
	var total int64
	for _, f := range files {
		fi, _ := os.Stat(f)
		sizes = append(sizes, fi.Size())
		total += fi.Size()
	}
	slices.Sort(sizes)

	// Cost of one checkpoint write at day 30 (encode + gzip + save).
	r := checkpoint.Latest(ctx, st, city.Generate(42), 30*86400, nil)
	var writes []float64
	for range 5 {
		t0 := time.Now()
		blob, h, err := checkpoint.Encode(r.Engine, r.History, "")
		if err != nil {
			t.Fatal(err)
		}
		h.Tick = r.Engine.Tick
		if err := (checkpoint.Dir{Root: t.TempDir()}).Save(ctx, h, blob); err != nil {
			t.Fatal(err)
		}
		writes = append(writes, time.Since(t0).Seconds())
	}
	slices.Sort(writes)
	t0 := time.Now()
	for range 5 {
		_ = checkpoint.Latest(ctx, st, city.Generate(42), 30*86400, nil)
	}
	loadS := time.Since(t0).Seconds() / 5

	// After: warm store. Exactly at a checkpoint, and the worst case: 5 min
	// before the next checkpoint, so 5 h 55 min of replay. The median of 3
	// runs is reported.
	median := func(base int64) (float64, float64, int64) {
		var tot, ff []float64
		var from int64
		for range 3 {
			res, _, err := RunWith(ctx, spec(base), nil, opt)
			if err != nil {
				t.Fatal(err)
			}
			if base%86400 == 0 && res.ResultHash != hashes[base/86400] {
				t.Fatalf("warm run at %d changed the result", base)
			}
			tot, ff, from = append(tot, res.FastForwardS+res.RunS), append(ff, res.FastForwardS), res.RestoredFromTick
		}
		slices.Sort(tot)
		slices.Sort(ff)
		return tot[1], ff[1], from
	}
	for _, d := range days {
		rows[d].AtCkptS, rows[d].AtCkptFF, _ = median(d * 86400)
		rows[d].WorstS, rows[d].WorstFF, rows[d].WorstFrom = median(d*86400 - 300)
	}

	speedPlain := float64(30*86400) / plain.FastForwardS
	speedCold := float64(30*86400) / cold.FastForwardS
	var b strings.Builder
	fmt.Fprintf(&b, "\n| Branch point | Before | After, at a checkpoint | After, worst case (5 h 55 min replay) |\n|---|---|---|---|\n")
	for _, d := range days {
		w := rows[d]
		fmt.Fprintf(&b, "| Day %d | %.2f s (rebuild %.2f s) | %.2f s (rebuild %.2f s) | %.2f s (rebuild %.2f s) |\n",
			d, w.BeforeS, w.BeforeFF, w.AtCkptS, w.AtCkptFF, w.WorstS, w.WorstFF)
	}
	fmt.Fprintf(&b, "\ncheckpoints written over 30 days: %d, total %.1f MB, size min/median/max %.2f/%.2f/%.2f MB\n",
		len(sizes), float64(total)/1e6, float64(sizes[0])/1e6, float64(sizes[len(sizes)/2])/1e6, float64(sizes[len(sizes)-1])/1e6)
	fmt.Fprintf(&b, "one checkpoint write at day 30 (median of 5): %.3f s; one restore (load+verify+decode): %.3f s\n", writes[2], loadS)
	fmt.Fprintf(&b, "30-day replay: %.1f s without checkpoints (%.0f sim-s/s), %.1f s writing one every 6 h (%.0f sim-s/s): overhead %.1f%%\n",
		plain.FastForwardS, speedPlain, cold.FastForwardS, speedCold, 100*(cold.FastForwardS-plain.FastForwardS)/plain.FastForwardS)
	t.Log(b.String())

	if out := os.Getenv("NEXUS_BENCH_OUT"); out != "" {
		raw, _ := json.MarshalIndent(map[string]any{
			"rows": rows, "checkpoint_sizes_bytes": sizes, "write_s_median": writes[2], "restore_s": loadS,
			"plain_30d_ff_s": plain.FastForwardS, "cold_30d_ff_s": cold.FastForwardS, "sim_version": sim.CodeVersion(),
			"measured_at": time.Now().Format(time.RFC3339),
		}, "", "  ")
		_ = os.WriteFile(out, raw, 0o644)
	}
}
