package checkpoint

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Dir stores checkpoints as files: <root>/<sim_version>/<seed>/<tick>.ckpt.
// It is used by the headless runner, tests and benchmarks; scenario workers
// use the PostGIS store so that every replica shares one set.
type Dir struct{ Root string }

func (d Dir) path(version string, seed, tick int64) string {
	return filepath.Join(d.Root, version, strconv.FormatInt(seed, 10), strconv.FormatInt(tick, 10)+".ckpt")
}

func (d Dir) Ticks(_ context.Context, version string, seed, maxTick int64) ([]int64, error) {
	entries, err := os.ReadDir(filepath.Join(d.Root, version, strconv.FormatInt(seed, 10)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, en := range entries {
		name, ok := strings.CutSuffix(en.Name(), ".ckpt")
		if !ok || en.IsDir() {
			continue
		}
		if t, err := strconv.ParseInt(name, 10, 64); err == nil && t <= maxTick {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b int64) int { return cmp.Compare(b, a) })
	return out, nil
}

func (d Dir) Load(_ context.Context, version string, seed, tick int64) ([]byte, error) {
	b, err := os.ReadFile(d.path(version, seed, tick))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return b, err
}

// Save writes to a temporary file and renames it into place, so a crash
// never leaves a partial checkpoint under the real name.
func (d Dir) Save(_ context.Context, h Header, blob []byte) error {
	p := d.path(h.SimVersion, h.Seed, h.Tick)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(blob)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func (d Dir) Prune(ctx context.Context, keepVersion string, maxPerSeed int) (int, error) {
	versions, err := os.ReadDir(d.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, v := range versions {
		if !v.IsDir() {
			continue
		}
		if v.Name() != keepVersion {
			n, _ := countFiles(filepath.Join(d.Root, v.Name()))
			if err := os.RemoveAll(filepath.Join(d.Root, v.Name())); err != nil {
				return removed, err
			}
			removed += n
			continue
		}
		if maxPerSeed <= 0 {
			continue
		}
		seeds, err := os.ReadDir(filepath.Join(d.Root, v.Name()))
		if err != nil {
			return removed, err
		}
		for _, s := range seeds {
			seed, err := strconv.ParseInt(s.Name(), 10, 64)
			if err != nil || !s.IsDir() {
				continue
			}
			ticks, err := d.Ticks(ctx, keepVersion, seed, 1<<62)
			if err != nil {
				return removed, err
			}
			for _, t := range ticks[min(maxPerSeed, len(ticks)):] { // oldest ticks beyond the limit
				if err := os.Remove(d.path(keepVersion, seed, t)); err != nil {
					return removed, fmt.Errorf("prune: %w", err)
				}
				removed++
			}
		}
	}
	return removed, nil
}

func countFiles(root string) (int, error) {
	n := 0
	err := filepath.WalkDir(root, func(_ string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			n++
		}
		return nil
	})
	return n, err
}
