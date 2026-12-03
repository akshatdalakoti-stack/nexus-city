# Benchmarks

Every number here was measured on this project. Each section says **when**, **on what** and
**under which conditions**. Where a result is weak or loses to a simple baseline, it is shown as
it is.

> **Everything is synthetic.** The models are trained and tested on data from the project's own
> simulator. Their scores show how well they learned *the simulator*, not how they would do on a
> real city. Nothing here was compared against real-world data.

**Machine:** AMD Ryzen 7 7445HS (laptop), 15 GB RAM, Windows 11, Go 1.26.4, Python 3.12.
**Kubernetes figures:** Docker Desktop Kubernetes, one node, on the same laptop.

| Section | Measured |
|---|---|
| Simulation speed | 2026-11-26 (re-run for this page) |
| Tests, CI, checkpointing | 2026-12-03 |
| ML models | Trained and evaluated 2026-11-19 (`ml/reports/`) |
| Scenarios, autoscaling, memory, images, frontend | 2026-11-21, during the Kubernetes and polish phases (not re-run since) |

## 1. Simulation speed

`go run ./cmd/headless -seed 42 -days N -quiet`, no output files, three runs each.

| Simulated time | Wall time (3 runs) | Simulated seconds per wall second | Final state hash |
|---|---|---|---|
| 48 h | 6.56 / 6.61 / 6.92 s | ~25,000–26,300 | `35a4e9e96b07` all 3 runs |
| 168 h (7 days) | 20.89 / 21.05 / 21.46 s | ~28,200–29,000 | `9e391841bfa9` all 3 runs |

- **Determinism:** every repeat ended in the same state hash.
- **Scenario cost:** a what-if scenario first rebuilds the city at its branch point. Without a
  checkpoint that means re-simulating from the seed, about **3–3.5 s per simulated day**. With
  checkpoints it is under 1.1 s wherever the branch point is ([§ 6](#6-checkpointing)).

## 2. Tests

Run on 2026-12-03, on the laptop above, with a throwaway `postgis/postgis:17-3.5-alpine` container
for the database tests:

| Suite | Result |
|---|---|
| Go (`core`, `go test ./...` with `NEXUS_TEST_DATABASE_URL` set) | 66 passed, 0 failed; 1 skipped (the opt-in checkpoint benchmark) |
| Go race detector (`-race` on gateway, simworker, scenarioworker) | No races reported |
| Determinism (`scripts/check-determinism.sh`) | Same hash on both runs for seeds 42 and 7; seeds 42, 7 and 2026 match the golden hashes |
| ML (`ml`, `pytest`) | 21 passed with trained models; 12 passed and 9 skipped without them |
| Assistant (`assistant`, `pytest`) | 25 passed, 0 failed |
| Web (`npm run lint`, `npm run typecheck`, `npm run build`) | No errors |
| Web tests (`npm test`, Vitest) | 4 passed (dashboard: 2, scenario form: 2), about 10 s |

**CI.** [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) runs all of the above on every push
and pull request, in four parallel jobs: Go, determinism, Python (ml and assistant) and web.

**CI time on GitHub.** The first four runs, one per pushed commit on 2026-12-03, on
GitHub-hosted `ubuntu-latest` runners. All passed. The jobs run in parallel, so the Go job sets the
total.

| Commit | Total | Go (incl. PostGIS) | Determinism | Python (ml) | Python (assistant) | Web |
|---|---|---|---|---|---|---|
| `3d71587` (CI added) | 166 s | 161 s | 28 s | 29 s | 11 s | 53 s |
| `78b08b5` (checkpointing) | 173 s | 169 s | 19 s | 28 s | 14 s | 38 s |
| `02bf3ec` (web tests) | 124 s | 120 s | 39 s | 36 s | 12 s | 48 s |
| `06622fa` (README) | 140 s | 136 s | 27 s | 31 s | 16 s | 53 s |

The Go job's time varies by about 50 s between runs on the same code size, which is runner
variance, not a trend. The database tests really ran: in the first run the `store` package took 11.7 s
and `scenarioworker` 21.8 s, against well under a second when they skip.

The honest part:

- **9 ML tests skip in CI.** They need trained models, which are not in git. They pass locally after
  `nexus-ml train all`.
- **The race detector covers 3 of 8 Go packages.** Those are the packages that start goroutines,
  plus the integration test that runs them together. The rest is single-threaded simulation and
  database code, where `-race` would make the run about 10× slower without checking anything new.
- **Database tests used to clash.** With a database configured, `go test ./...` failed, because
  each package dropped the shared schema while another package was using it. Each test now creates
  its own scratch database.
- **Web tests are narrow.** They cover the dashboard and the scenario form in jsdom, against a mocked
  gateway. Nothing is tested in a real browser.

## 3. Machine learning

### Setup

- **Data:** trained on simulator seeds 101–103.
  - Days 0–20 are for training and days 20–24 for validation (early stopping).
  - The **test** set is days 24–28.
  - The **holdout** set is a city layout (seed 104) the models never saw.
- **No leakage:**
  - rows whose target falls into a later split are dropped (an embargo);
  - the live city (seed 42) is never used for training;
  - tests check that features never see the future, and that training and live inference build
    the same features.
- **Metric:** MAE is the mean absolute error. Lower is better.

### Traffic: road congestion index (0 = free flow, 1 = jammed)

| Horizon | XGBoost | Ridge (best baseline) | Persistence | Same time yesterday | Gain vs best |
|---|---|---|---|---|---|
| 15 min, test | 0.043 | 0.049 | 0.053 | 0.066 | 10.9% |
| 30 min, test | 0.045 | 0.051 | 0.057 | 0.066 | 12.0% |
| 60 min, test | 0.046 | 0.054 | 0.062 | 0.066 | 15.8% |
| 15 / 30 / 60 min, unseen city | 0.050 / 0.053 / 0.054 | 0.056 / 0.059 / 0.063 | — | — | 9.6 / 10.8 / 15.1% |

**Read honestly:**
- XGBoost beats a plain linear model (ridge) by only **10–16%**.
- In weekday rush hours, the error is about **3× higher** (MAE 0.14–0.15).
- The error barely grows from 15 to 60 minutes. Single-road congestion is noisy because each agent
  stands for 8 vehicles, and that noise floor dominates.

### Energy: district demand in MW, 1–24 h ahead

| Horizon | XGBoost | 7-day seasonal naive (best baseline) | 24 h seasonal naive | Gain vs best |
|---|---|---|---|---|
| 1 h, test | 1.26 | 2.67 | 3.24 | 52.9% |
| 12 h, test | 1.48 | 2.67 | 3.29 | 44.5% |
| 24 h, test | 1.70 | 2.73 | 3.50 | 37.9% |
| 1 h / 24 h, unseen city | 1.35 / 1.61 | 2.76 | 2.98 | 51.0 / 41.7% |

**Read honestly:**
- The simulator's demand is a smooth daily profile plus noise, so this task is easier than real
  grid forecasting.
- The model sees no weather **forecast**, only current and past temperature.

### PM2.5: station reading (synthetic µg/m³), 30 and 60 min ahead

| Horizon | XGBoost | Persistence (only baseline) | Gain |
|---|---|---|---|
| 30 min, test / unseen city | 1.08 / 1.41 | 1.66 / 2.04 | 34.6 / 31.0% |
| 60 min, test / unseen city | 1.31 / 1.86 | 2.58 / 3.30 | 49.4 / 43.7% |

**Read honestly:**
- The only baseline is persistence (the last reading carried forward), which is weak.
- The error rises about **30–42%** on the unseen city.
- The pollution model is a toy dispersion model, **not** an air-quality model.

### Anomaly detection: Isolation Forest vs simple rules

F1 combines precision and recall; higher is better. Labels are the anomalies the simulator injects
on purpose.

| Domain | Split | Isolation Forest F1 | Rule baseline F1 | Winner |
|---|---|---|---|---|
| Traffic (roads) | test | 0.123 | 0.152 | **Rules** |
| Traffic (roads) | unseen city | 0.140 | 0.140 | Tie |
| Energy (districts) | test | 0.291 | 0.766 | **Rules, by far** |
| Energy (districts) | unseen city | 0.314 | 0.312 | Tie |
| Air (stations) | test | 0.475 | 0.718 | **Rules** |
| Air (stations) | unseen city | 0.444 | 0.646 | **Rules** |

**Read honestly:**
- The learned detector **never clearly beats simple rules.** That is why the rule alerts stay
  primary and the forest is shown only as a second opinion.
- Traffic precision is **7–9%** for both methods, so more than 9 in 10 traffic flags are false
  alarms.

## 4. System

Measured on 2026-11-21 on Docker Desktop Kubernetes (one node). Not re-run since.

| What | Result | Conditions |
|---|---|---|
| One 2-hour what-if scenario | 1.5–3 s, including model forecasts | Branching at 08:00 on day 1, before checkpoints existed. For branch latency with checkpoints, see [§ 6](#6-checkpointing). |
| Autoscaling, 12-scenario burst | 0 → 1 worker at 4 s, 3 workers at 34 s, queue empty at 63 s, back to 0 at ~123 s | KEDA, 0–3 workers. 18 test scenarios completed on 4 different pods, none failed. |
| Idle memory per service | ML (4 models) ~380 MiB, assistant ~70 MiB, gateway ~25 MiB, recorder ~19 MiB, sim ~17 MiB | Measured at idle; under load is higher |
| Container images | Go services ~22–28 MB each, assistant ~245 MB, web ~313 MB, ML serving image 623 MB (was 1.51 GB) | The ML image with all four models baked in is 727 MB |
| Gateway data endpoints | < 10 ms at p95 | Local, single user |
| Overview page main thread | Blocked ~3.5% of the time (was ~20%) at 60× speed | Chrome long-task measurement over 15 s; other pages had 0 long tasks |

## 5. What these numbers do not show

- **Real-world accuracy.** No model was tested on real data.
- **Load.** There was no load test with many concurrent users or WebSocket clients. Latency figures
  are for a single local user.
- **Availability.** Everything ran on a single machine; there is no measure of uptime or failover.
- **LLM quality.** City Intelligence answers took 10–30 s in testing, and about a minute when they
  ran a scenario. There is no benchmark of answer correctness. A grounding check flags numbers that
  don't appear in the data, but it can't catch wrong reasoning about correct numbers.

## 6. Checkpointing

Measured on 2026-12-03 on the laptop above, with Docker stopped and nothing else running, by
`TestBranchLatencyBenchmark` in `core/internal/scenario/bench_test.go`:

```
NEXUS_BENCH=1 go test -run BranchLatency -v -timeout 60m ./internal/scenario
```

**Setup:**

- seed 42;
- a 2-hour road closure (R102);
- checkpoints every 6 simulated hours, written by one cold 30-day run into a directory store;
- the time is the scenario's whole run inside `scenario.RunWith`: rebuilding the city at the branch
  point, then simulating both branches. Queueing and model forecasts are not included;
- "Before" is one run. "After" is the median of 3.
- The result hash was the same with and without checkpoints in every case.

| Branch point | Before (replay from the seed) | After, branching exactly at a checkpoint | After, worst case (5 h 55 min of replay) |
|---|---|---|---|
| Day 1 | 4.94 s (rebuild 4.38 s) | 0.66 s (rebuild 0.23 s) | 0.87 s (rebuild 0.48 s) |
| Day 3 | 13.10 s (rebuild 12.43 s) | 0.68 s (rebuild 0.26 s) | 0.93 s (rebuild 0.51 s) |
| Day 7 | 28.09 s (rebuild 27.51 s) | 0.65 s (rebuild 0.24 s) | 0.92 s (rebuild 0.52 s) |
| Day 14 | 51.53 s (rebuild 50.98 s) | 0.65 s (rebuild 0.23 s) | 0.96 s (rebuild 0.55 s) |
| Day 30 | 102.77 s (rebuild 102.23 s) | 0.67 s (rebuild 0.24 s) | 0.94 s (rebuild 0.54 s) |

| What | Result |
|---|---|
| Daytime worst case: day 7, 17:25 (replay 11:30 → 17:25), 3 runs | 2.20–2.25 s (rebuild 1.06–1.08 s), against 30.4 s from the seed |
| Checkpoint size | 0.48 MB (first, 6 h of history) to 1.71 MB; median 1.58 MB |
| Storage for 30 simulated days (120 checkpoints, one seed) | 185.9 MB |
| One checkpoint write at day 30 (encode, gzip, save; median of 5) | 0.133 s |
| One restore (load, verify the checksum, decode) | 0.240 s |
| Simulation speed while writing checkpoints | 30-day replay 102.2 s → 114.9 s (25,355 → 22,565 sim-s/s): **12.4% slower** |

The honest part:

- **Latency no longer grows with the branch point.** Branching at day 30 costs the same as at day 1.
  The remaining cost is the restore (~0.24 s), up to one interval of replay, and the scenario itself.
- **The "worst case" column is mostly night.** Those branch points sit 5 minutes before a
  checkpoint, at 05:25, so the 5 h 55 min of replay covers the quiet night. A replay over a busy
  afternoon costs about twice as much (the daytime row), and the 2-hour scenario itself also takes
  longer at that time of day.
- **The first scenario far into a run is not faster.** Someone has to replay from the seed once. That
  cold run is 12.4% slower than before, because it writes checkpoints on the way. Only later
  scenarios benefit.
- **Storage is the price.** Most of each checkpoint (about 1 MB of 1.6 MB) is the 24 hours of
  5-minute telemetry that scenarios hand to the forecast models. A store that kept each telemetry
  sample once, instead of once per checkpoint, would need about what the first checkpoint takes
  (0.48 MB, which carries only 6 h of history) per interval: roughly 3× less. This was not built.
- **Directory store only.** These numbers use the directory store on a local SSD. The PostGIS store
  that workers use is tested for correctness, not benchmarked.
- **One machine, few repeats.** "Before" is a single run per branch point, and the laptop's speed
  varies between runs (the same 1-day rebuild took ~3 s in November and 4.4 s here).
