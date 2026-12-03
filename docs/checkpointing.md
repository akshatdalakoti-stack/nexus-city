# Simulation checkpointing

A what-if scenario needs the city's exact state at its branch tick *T*. Before checkpoints, the only
way to get that state was to re-simulate from the seed: about 3 s per simulated day on a laptop. Branch
latency therefore grew with *T*, and branching was capped at 7 simulated days.

A **checkpoint** is a serialized copy of the engine's complete state at some tick *S*. To branch at *T*,
a worker loads the newest checkpoint with *S* ≤ *T* and replays only *T* − *S* steps. With checkpoints
every 6 simulated hours, the replay is at most 6 h (about 0.75 s) wherever *T* is.

The rule this design must never break: **a restored engine must behave bit-for-bit like one that was
replayed from the seed.** The final state hash for a given `(seed, N)` must not depend on whether a
checkpoint was used.

Code: `core/internal/sim/snapshot.go` (engine state), `core/internal/checkpoint/` (file format, stores,
restore-with-fallback), `core/internal/scenario/scenario.go` (`RunWith`), `core/internal/store/`
(PostGIS store). Measurements: [benchmarks.md § 6](benchmarks.md#6-checkpointing).

## 1. What a snapshot contains

### Engine state (`sim.Engine`, `core/internal/sim/engine.go`)

Every field of `Engine` is either **serialized** or **derived**, meaning `sim.New(city)` rebuilds it
from the city. A test (`TestSnapshotCoversEveryEngineField`) lists the struct's fields by reflection
and fails if a new field is in neither list. Without it, someone could add state to the engine and
silently break restores.

**Serialized:**

| Field | Type, where defined | What it is |
|---|---|---|
| `Seed`, `Tick` | `engine.go` | Run seed and current step (`sim_time` = `Epoch + Tick` seconds, so it is not stored separately) |
| `sources` | `[7]*rand.PCG`, `engine.go` | **PRNG state** of the 7 random streams (traffic, incident, environment, energy, sensor fault, emergency, anomaly), via `PCG.MarshalBinary` |
| `vehicles` | `[]*vehicle`, `traffic.go` | Every agent: `id`, `route` (`[]city.Link{Road, To, Dir}`), `leg`, `pos`, `speed`, `waiting`, `originDist`, `destDist`, `depart` |
| `nextVehID` | `int64` | Next vehicle id |
| `roads` | `[]roadState`, `traffic.go` | Per road: `count[2]`, `density[2]`, `speed[2]`, `laneFactor`, active `incident` id |
| `travelS` | `[]float64` | Minute-averaged travel time per road, used for routing |
| `envPhase` | `[8]float64`, `environment.go` | Weather cycle phases, drawn from the environment stream at tick 0 |
| `weather` | `events.Weather` | Current temperature, humidity, wind |
| `pm` | `[]float64` | PM2.5 field (one value per grid cell) |
| `stacks` | `[]stack`, `environment.go` | Industrial stack positions and districts, drawn from the environment stream at tick 0 |
| `stations` | `[]stationState`, `environment.go` | Air-quality sensors: `facility`, `cell`, `status`, `faultUntil`, `last` |
| `energy` | `[]energyState`, `services.go` | Per district: AR(1) noise `ar` and `demand` |
| `incidents`, `incSeq` | `[]*incident`, `services.go` | Active incidents (`id`, `road`, `severity`, `start`, `end`) and the id counter |
| `calls`, `callSeq` | `[]call`, `services.go` | Emergency calls in the last hour (`id`, `tick`, `district`, `hospital`, `etaS`) and the id counter |
| `surges`, `releases` | `[]disturbance`, `anomalies.go` | Injected energy surges and emission releases (`factor`, `end`) |
| `alerts` | `*alertBook`, `telemetry.go` | Open alerts (`map[string]*events.Alert`) and hysteresis streaks (`map[string]int`) |
| `tripsRing` | `[60]tripMinute`, `engine.go` | Completed trips per minute over the last hour |
| `acc` | `minuteAcc`, `traffic.go` | Per-minute accumulators: `steps`, `flow`, `cong`, `speed`, `queue`, `queueNS`, `trips`, `tripSecs`. These are non-empty between minute boundaries. |
| `latest` | `*events.Telemetry` | Latest minute observation (`Engine.Latest()`) |
| `lastRoadObs` | `[]events.RoadObs` | Road observations of the last closed minute |
| `outTelem`, `outEvents` | `[]*events.Telemetry`, `[]events.Event` | **Pending output queues**: produced but not yet drained |
| `iv` | `interventionState`, `interventions.go` | What-if state: `closed`, `anyClosed`, `demandFactor`, `adaptive`, adaptive signal splits `greenNS`, `emission`, `tempDelta` |
| `stats` | `Totals`, `engine.go` | Cumulative trip counters |

**Signals** have no state of their own. A fixed-time signal's phase is a pure function of `Tick` and
the node's plan in the city. Adaptive splits are in `iv.greenNS`. **Weather** is recomputed each
minute from `Tick` and `envPhase`, but the current value is stored anyway, because between minute
boundaries it is the value computed at the last boundary.

**Derived** (rebuilt by `sim.New(city.Generate(seed))`, never stored): `City`, `popW`, `jobW`,
`actW`, `cellDist`, `hospitals`, and the `*rand.Rand` wrappers `rTraffic` … `rAnomaly`. The wrappers are
re-bound to the restored sources. A `math/rand/v2` `Rand` holds no state beyond its `Source`, so
re-binding is exact.

### Scenario history (`core/internal/scenario`)

A scenario also keeps the last 24 h of 5-minute telemetry (`HistorySamples` = 289) from its replay.
It hands this window to the forecast models. A restored engine cannot reproduce that window, so a
**checkpoint** = engine snapshot + this history at the same tick. Without the history, scenarios that
used a checkpoint would get different forecasts from ones that replayed from the seed.

## 2. Deterministic serialization

Snapshots are canonical JSON, built from an explicit struct of exported fields (`engineState` in
`snapshot.go`). The engine's own structs are not encoded with reflection.

- **Order:** slices keep their order, and the order means something: vehicles are moved in slice
  order.
- **Maps:** Go randomizes map iteration order. The alert book's two maps are converted to slices
  **sorted by key** before encoding, so the bytes never depend on iteration order. One map remains,
  inside pending events (`events.Event.Data`, `map[string]any`). `encoding/json` documents that it
  writes map keys in sorted order. Its numbers decode as `float64`, not `int`, but they re-encode to
  the same bytes, which is all that consumers of the event stream see.
- **Floats:** `encoding/json` writes the shortest decimal that parses back to the same `float64`, so
  every value is restored bit for bit, including `-0`. `NaN` and `±Inf` cannot be encoded. If one
  ever appears, `Snapshot()` returns an error and no checkpoint is written. Nothing is silently
  rounded.
- **Times:** every simulated time is `Epoch + Tick`, in UTC, with no monotonic clock reading, so
  RFC 3339 with nanoseconds round-trips exactly.
- **Shared pointers:** `latest` is the same object as the last entry of `outTelem` when that queue is
  non-empty, and `latest.Roads` shares its backing array with `lastRoadObs`. Restore re-links both.
  Vehicle routes may share backing arrays. They are never modified in place (see `Clone`), so
  separate copies behave identically.
- **Property:** `Snapshot(Restore(Snapshot(e))) == Snapshot(e)`, byte for byte
  (`TestSnapshotRoundTripBytes`).

The canonical JSON is gzip-compressed for storage. Checksums cover the **uncompressed** bytes, so
nothing relies on gzip producing the same compressed bytes twice.

## 3. Format and versions

```
NXCKPT\n
{"schema":1,"sim_version":"...","city_version":"city-gen/1","seed":42,"tick":86400,
 "run_id":"...","payload_bytes":1234567,"payload_sha256":"..."}\n
<gzip(payload JSON: {"engine": {...}, "history": [...]})>
```

- **`schema`**: the layout of the checkpoint itself. It is bumped by hand when `engineState` or
  the payload changes shape.
- **`sim_version`**: a **content hash of the simulation code**, computed at start-up from the
  embedded (`go:embed`) non-test `.go` files of the `sim`, `city` and `events` packages, plus
  `city.Version`. Line endings are normalized first, so Windows and Linux builds agree. Any change
  to that code gives a new version, and every older checkpoint is rejected rather than used. No one
  has to remember to bump a number. The cost: a comment-only edit also invalidates checkpoints. That
  errs on the safe side, and the price is one full replay.
- A checkpoint is accepted only if the magic line, `schema`, `sim_version`, `seed` and `tick` all
  match what was asked for and the payload's SHA-256 matches the header.

## 4. Storage, keys and retention

`checkpoint.Store` is a small interface (`Ticks`, `Load`, `Save`, `Prune`) with two implementations:

| Store | Used by | Why |
|---|---|---|
| **PostGIS**, table `sim_checkpoints` (migration `002_checkpoints.sql`) | Scenario workers | Workers scale 0–3 with KEDA and keep no disk between runs. A table is shared by every replica and survives scale-to-zero. |
| **Directory**, `<dir>/<sim_version>/<seed>/<tick>.ckpt` | `headless`, tests, benchmarks | No database needed. Files are written to a temporary name and renamed, so a crash never leaves a half-written checkpoint under the real name. |

**Key: `(sim_version, seed, tick)`, with `run_id` stored for provenance only.** This differs from
the requested `(run_id, seed, tick)`, on purpose:

- The engine state after *N* steps depends only on `(seed, N)`.
- A scenario is specified by `(seed, base_tick)`; `scenario.Spec` has no run id.
- Two runs with the same seed therefore share checkpoints.
- This holds because checkpoints are written only during the baseline replay, before the engine is
  cloned and the intervention applied. Live runs never apply interventions.

**Interval:** `CHECKPOINT_INTERVAL_MIN` (default **360**, must be a multiple of 60; 0 disables
checkpoints). This is the memory-versus-replay trade-off:

- the worst-case replay after loading is one interval, about 3 s per simulated day of interval;
- storage per seed is (run length ÷ interval) × checkpoint size.

Halving the interval halves the worst-case replay and doubles the storage. The measured sizes and
times are in [benchmarks.md § 6](benchmarks.md#6-checkpointing).

**Retention:** when a scenario worker starts, it deletes checkpoints of every other `sim_version`
(they can never be used again). It also keeps at most `CHECKPOINT_MAX_PER_SEED` (default **240**, 60
simulated days at 6 h) per seed, dropping the lowest ticks first, because scenarios branch near the
live time by default.

## 5. Branching algorithm (`scenario.RunWith`)

1. List the stored ticks for `(sim_version, seed)` that are ≤ `base_tick`, newest first.
2. Load and verify each in turn until one passes every check in § 3. Restore the engine and the
   history from it.
3. If none passes, start from `sim.New(city)` at tick 0, as before.
4. Replay to `base_tick` in chunks that stop at every interval boundary. At each boundary above the
   restored tick that is not already stored and valid, write a checkpoint. A store error is logged
   and never fails the scenario.
5. Clone into the baseline and scenario branches and run them, exactly as before.

`Result.RestoredFromTick` records where the replay started (0 = from the seed). The result hash does
not include it: the outcome is the same either way, and the tests check exactly that.

The first scenario far into a run still pays the full replay once, and every later scenario reuses
the checkpoints that replay wrote. The gateway now accepts any `base_tick` from 0 up to the live
run's current tick. That replaces the 7-day cap with a bound that keeps the unauthenticated API from
being asked to simulate an arbitrary future.

## 6. Failure modes

| Failure | Detection | What happens |
|---|---|---|
| Corrupt or truncated checkpoint | Magic line, gzip CRC, payload SHA-256 or strict JSON decode fails | Logged and skipped. The next older checkpoint is tried, and then a full replay from the seed. The replay re-writes the bad slot when it passes it. |
| Partial write | Directory store: temp file + rename. PostGIS: single-row `INSERT … ON CONFLICT` | A reader never sees a partial checkpoint under the real key |
| Missing checkpoint | No stored tick ≤ `base_tick` | Full replay from the seed, which writes checkpoints for next time |
| Version mismatch (older sim build) | `sim_version` is part of the key and is checked again in the header | Never listed and never used; deleted by retention |
| Header disagrees with key | `seed` / `tick` in the header differ from the key | Rejected like a corrupt checkpoint |
| Store unavailable | `Ticks`/`Load`/`Save` return errors | Logged; the scenario falls back to a full replay |
| Snapshot misses some state | `TestSnapshotCoversEveryEngineField` plus the property test below | CI fails before such a build ships |

## 7. Tests

- **Property:** for several seeds and random ticks *T*, including mid-minute ticks, restoring the
  checkpoint at or before *T* and replaying to *T* gives the same `StateHash` and the same full
  snapshot bytes as replaying from the seed (`TestRestoreThenReplayMatchesFullReplay`). Comparing
  snapshot bytes is the stronger check, because `StateHash` does not cover the PRNG state.
- **Round trip:** serialize → deserialize → serialize gives identical bytes, including pending queues
  and active interventions.
- **Corruption:** a corrupted newest checkpoint falls back to an older one, and the scenario's result
  hash and forecast history equal those of a full replay. A version mismatch and a missing checkpoint
  fall back too.
