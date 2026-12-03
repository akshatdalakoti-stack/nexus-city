# Nexus City — Deterministic City Simulation with Reproducible What-If Branching

A simulation of **Nexus City**, a fictional city of ~360,000 people, built so that every run can
be reproduced exactly and branched to test decisions.

> **Everything here is synthetic.** Every value comes from the simulation, and nothing is a
> measurement of a real city. Model scores show how well a model learned the simulator, not
> real-world forecasting skill.

1. **A deterministic Go simulation.** It runs the city's traffic, signals, incidents, weather, air
   quality, electricity demand and emergency calls in fixed one-second steps. The state after *N*
   steps is a pure function of `(seed, N)`: clock speed, pauses and how often results are read
   never change it, and the tests check this with a hash of the state.
2. **Reproducible what-if branching.** A scenario rebuilds the city at a chosen moment from the
   nearest [checkpoint](docs/checkpointing.md) (a full engine snapshot, written every 6 simulated
   hours), clones it into a baseline branch and a scenario branch, applies one
   change (a road closure, adaptive signals, a heatwave, …) and compares them. The same spec
   always gives the same result hash. Scenarios run asynchronously: the gateway queues them on
   Redis Streams, and Go scenario workers in a consumer group run them, scaled from 0 to 3 by
   **KEDA** on the queue's lag and in-flight count.
3. **Layers on top of the simulation.**
   - **XGBoost and Isolation Forest** models, trained on *other* simulated cities, forecast and
     watch the live city.
   - **City Intelligence**, an assistant, answers questions from live data, forecasts and scenario
     runs, and checks every number against its source.
   - A **Next.js command center** shows it all in real time. The system runs on **Kubernetes**,
     with Prometheus and Grafana monitoring every service.

[![CI](https://github.com/akshatdalakoti-stack/nexus-city/actions/workflows/ci.yml/badge.svg)](https://github.com/akshatdalakoti-stack/nexus-city/actions/workflows/ci.yml) ![go](https://img.shields.io/badge/Go-1.26-00ADD8) ![python](https://img.shields.io/badge/Python-3.12-3776AB) ![next](https://img.shields.io/badge/Next.js-16-black) ![k8s](https://img.shields.io/badge/Kubernetes-KEDA-326CE5)

## My contribution

<!-- TODO: fill in. -->
TODO

## Demo Video

A short walkthrough of every feature:
- the live city and the digital twin map;
- AI forecasts and the model benchmarks;
- a what-if road closure;
- City Intelligence;
- Kubernetes autoscaling.

Waiting periods are sped up 8× and labelled on screen.

https://github.com/user-attachments/assets/906e56cf-4243-4b6c-b3a4-f6cf3bef87f3

## Features

| Page | What it does |
|---|---|
| **Overview** | City-wide congestion, grid load, PM2.5, live alerts and events |
| **Live Twin** | MapLibre map with moving vehicles, layers, an entity inspector, replay of past hours and a +30 min forecast overlay |
| **AI Predictions** | Roads to watch, the 24 h electricity outlook, air quality in an hour, anomaly flags and live accuracy against baselines |
| **Model Lab** | The benchmark for each served model: test days vs an unseen city, hard cases, feature importance |
| **Scenario Lab** | Close roads, add demand, try adaptive signals, an industrial spike or a heatwave, then compare baseline and scenario side by side |
| **City Intelligence** | A chat assistant with nine data tools, either an OpenAI-compatible LLM or a rule-based mode, plus a grounding check on every number |
| **Infrastructure** | Live pods, workloads and KEDA autoscaling read from the Kubernetes API and Prometheus |

## Architecture

```mermaid
flowchart LR
  UI["Next.js command center"] <-->|REST + WebSocket| GW["API gateway (Go)"]
  SIM["Simulation worker (Go)"] -->|XADD| R[("Redis Streams")]
  R -->|XREAD| GW
  R --> ML["Forecast + anomaly services (Python)"]
  ML -->|forecasts| R
  GW -->|scenario queue| R
  R -->|consumer group| SW["Scenario workers (Go, 0–3 via KEDA)"]
  SW --> PG[("PostgreSQL + PostGIS")]
  R --> REC["Recorder (Go)"] --> PG
  GW <--> AS["City Intelligence (Python)"]
  AS -.-> LLM["OpenAI-compatible LLM (optional)"]
```

- **One clock, one schema:** the simulation owns the clock, and every message shares one envelope
  (`schema`, `run_id`, `seed`, `tick`, `sim_time`, `payload`).
- **Deterministic branching:** the state after *N* steps depends only on `(seed, N)`. A scenario
  restores the newest checkpoint before its branch point, replays the rest, then clones the engine
  into a baseline branch and a scenario branch. The same spec always gives the same result hash,
  with or without checkpoints. Design: [docs/checkpointing.md](docs/checkpointing.md).
- **Async scenario execution:** the gateway queues an ID and returns at once. Workers in a Redis
  consumer group pick up scenarios, with at-least-once delivery and reclaim of stalled jobs.

The full design, event schemas, database schema and simulation model are in
[docs/architecture.md](docs/architecture.md).

## Tech stack

| Layer | Tools |
|---|---|
| Simulation, gateway, workers | Go 1.26, Redis Streams, WebSockets |
| Machine learning | Python 3.12, XGBoost, scikit-learn, FastAPI, MLflow, uv |
| Assistant | Python, FastAPI, OpenAI SDK (any OpenAI-compatible endpoint; Gemini by default) |
| Storage | PostgreSQL 17 + PostGIS 3.5 |
| Frontend | Next.js 16, Tailwind 4, shadcn/ui, MapLibre GL, Recharts, Motion |
| Platform | Docker, Kubernetes (Kustomize), KEDA, Prometheus, Grafana |

## Quick start

Copy `.env.example` to `.env` and set `POSTGRES_PASSWORD`:

```powershell
Copy-Item .env.example .env
```

Train the models once (about 8 minutes, needs Go and [uv](https://docs.astral.sh/uv/)). Without
them everything else still runs, and the prediction panels say that no model is available.

```powershell
cd ml
uv sync --extra tracking
uv run nexus-ml generate
uv run nexus-ml train all
```

### Option A: Docker Compose

```powershell
docker compose up --build
```

Open <http://localhost:3000>. The gateway is on <http://localhost:8080>. City Intelligence runs in
rule-based mode unless `LLM_API_KEY` (or `GEMINI_API_KEY`) is set. To add scenario workers:
`docker compose up -d --scale scenario-worker=3`.

### Option B: Kubernetes (Docker Desktop)

Create a cluster on Docker Desktop's Kubernetes page (kubeadm, 1 node), then:

```powershell
powershell -File deploy\k8s\build-images.ps1
powershell -File deploy\k8s\deploy.ps1
```

| Service | URL |
|---|---|
| Command center | <http://localhost:3000> |
| Gateway | <http://localhost:8080> |
| Grafana | <http://localhost:3001> |

Details are in [deploy/k8s/README.md](deploy/k8s/README.md).

### Option C: Local development

You need Go 1.26+, Node 24+, a Redis 7 compatible server on `localhost:6379`, and, for scenarios,
a PostGIS database. Run each service in its own terminal:

```powershell
cd core; go run ./cmd/sim          # simulation worker
cd core; go run ./cmd/gateway      # REST + WebSocket API
cd core; go run ./cmd/scenario     # scenario worker
cd core; go run ./cmd/recorder     # stream → database writer
cd ml; uv run nexus-ml serve --models traffic,energy,pm25,anomaly
cd assistant; uv run nexus-assistant serve
cd web; npm install; npm run dev
```

Set `REDIS_URL`, `DATABASE_URL` and the other variables from [`.env.example`](.env.example). The
simulation starts at **Mon 1 June 2026, 05:30**. Switch to **60×** in the top bar to watch the
morning rush build.

A 15-minute guided tour is in [docs/demo.md](docs/demo.md).

## Project structure

```
core/        Go module: simulation engine, city generator, gateway, scenario worker, recorder
  cmd/       sim · gateway · scenario · recorder · headless (offline batch runner)
  internal/  sim, city, scenario, gateway, bus, events, store (PostGIS + migrations), ...
ml/          Python package nexus_ml: datasets, features, forecasting, anomaly detection, FastAPI
assistant/   Python package nexus_assistant: tools, LLM loop, rule-based mode, grounding check
web/         Next.js command center
deploy/k8s/  Kustomize manifests, KEDA ScaledObject, Prometheus + Grafana, build/deploy scripts
docs/        Architecture, checkpointing design, benchmarks and demo script
```

## Machine learning

Models train only on cities other than the live one, use embargoed chronological splits and are
also tested on a held-out city. Tests guard against look-ahead leakage and train/serve skew.

## Benchmarks

Measured on a laptop (Ryzen 7 7445HS, 15 GB RAM). Full tables, dates and conditions are in
[docs/benchmarks.md](docs/benchmarks.md).

| What | Result | The honest part |
|---|---|---|
| Traffic forecast (XGBoost) | MAE 0.043–0.046 at +15/30/60 min | Only **10–16%** better than a plain ridge regression; rush-hour error is ~3× higher |
| Energy forecast (XGBoost) | 38–53% lower MAE than a 7-day seasonal baseline | The simulator's demand curve is smoother than a real grid's |
| PM2.5 forecast (XGBoost) | 35–49% lower MAE than persistence | Persistence is a weak baseline; error rises 30–42% on an unseen city |
| Anomaly detection (Isolation Forest) | F1 0.12–0.48 | **Loses to simple rules** or ties in every domain, so rules stay primary |
| Simulation speed | ~25,000–29,000 simulated seconds per second | Same final state hash on every repeat run |
| What-if scenario (2 h) | 0.7–2.3 s at any branch point, with checkpoints | The first scenario far into a run still replays from the seed once (~3.4 s per simulated day here) |
| Checkpointing (branch at day 30) | 102.8 s → 0.7 s (0.9–2.2 s in the worst case) | 1.6 MB per checkpoint, 186 MB for 30 days of one seed; writing them slows the simulation 12.4% |
| Autoscaling (12-scenario burst) | 0 → 3 workers in 34 s, back to 0 in ~2 min | Single-node Docker Desktop cluster |
| Tests | Go 66 passed (incl. PostGIS and checkpoint tests), ML 21 passed, assistant 25 passed, web 4 passed | CI has never run on GitHub yet (nothing pushed since it was added); 9 ML tests skip there because trained models are not in git; web tests cover two components only |

All model scores come from the project's own simulator, so they show how well the models learned
the simulator, not real-world skill. More in [ml/README.md](ml/README.md) and `ml/reports/`.

## Tests

```powershell
cd core; go test ./...
cd ml; uv run pytest
cd assistant; uv run pytest
cd web; npm run lint; npm run typecheck; npm test; npm run build
bash scripts/check-determinism.sh   # same seed -> same state hash
```

The tests cover:

- simulation determinism, and that clock speed never changes results;
- road-graph connectivity and schema compatibility between Go, Python and TypeScript;
- WebSocket delivery and an end-to-end flow from the worker through Redis and the gateway to REST;
- data leakage and train/serve parity for the models;
- scenario reproducibility, plus a complete scenario run through queue → worker → PostGIS → model
  service;
- checkpoints: restoring and replaying gives exactly the state of a full replay, and corrupt or
  stale checkpoints fall back without changing results;
- the web dashboard rendering live data from a mocked gateway, and the scenario form sending the
  right request.

Web tests use **Vitest** and Testing Library in jsdom, with `fetch` and `WebSocket` replaced by a fake
gateway that serves responses captured from a real one (`assistant/tests/fixtures`). Vitest was
chosen over Playwright because both tests are about components and request payloads, not browser
behaviour. They run in about 10 s with no browser download and no running backend. The cost is that
nothing renders for real: the WebGL map and the charts are not tested.

Go tests use an in-memory Redis (miniredis). The database tests run when `NEXUS_TEST_DATABASE_URL`
points at a PostGIS server, and are skipped otherwise. Each test creates and drops its own scratch
database on that server, so packages can run in parallel.

[CI](.github/workflows/ci.yml) runs on every push and pull request:

- **Go:** `gofmt`, `go vet` and `go test` with a PostGIS service container, so the database tests
  run instead of being skipped. The race detector runs on the packages that start goroutines.
- **Determinism:** [`scripts/check-determinism.sh`](scripts/check-determinism.sh) runs two seeds for a
  simulated day twice each and fails if the final state hashes differ. It also compares three seeds
  with the [golden hashes](core/testdata/golden-state-hashes.txt), so a change in simulation
  behaviour fails CI.
- **Python:** `uv sync --locked` and `pytest` for `ml/` and `assistant/`.
- **Web:** `npm ci`, lint, typecheck, Vitest and build.

## API

The gateway (port 8080) serves the whole system:

- **City and clock:** `/api/city`, `/api/clock`
- **Telemetry:** `/api/telemetry/*`, `/api/history/{kind}/{id}`, `/api/events`
- **Models:** `/api/models`, `/api/forecasts/*`, `/api/anomalies/latest`
- **Scenarios:** `/api/scenarios`
- **Assistant:** `/api/assistant/chat`
- **Infrastructure:** `/api/infra`
- **Live stream:** `/ws`
- **Metrics:** `/metrics` (every service has one)

The route table is in [core/internal/gateway/server.go](core/internal/gateway/server.go).

## Configuration

See [`.env.example`](.env.example). The only secrets are `POSTGRES_PASSWORD` and the optional
`LLM_API_KEY` (or `GEMINI_API_KEY`). They live in `.env`, which git ignores, and are never
written into the code or manifests.

## Limitations

This is a portfolio project, not a production system.

**Fixed since the first version:**
- **CI** now runs every test suite on each push and pull request, including the PostGIS tests, a
  race-detector run and a determinism check against golden state hashes. It has not run on GitHub
  yet, because nothing has been pushed since it was added.
- **The 7-day branching cap is gone.** Scenarios restore engine checkpoints instead of always
  replaying from the seed ([docs/checkpointing.md](docs/checkpointing.md)).
- **The web app has tests,** but only two component tests (see below).

What it still does **not** do:

**Data and models**
- **All data is synthetic.** No real city, sensor or grid data is used, and nothing was validated
  against reality.
- **Circular evaluation.** The models are trained and tested on the same simulator, so good scores
  partly reflect how simple the simulator is.
- **Weak spots:**
  - the anomaly detector does not beat simple rules;
  - the traffic model is only modestly better than linear regression;
  - the energy model has no weather forecast input.
- **Simple physics.** The PM2.5 model is a toy dispersion model, not an air-quality model.
- **Simple traffic.** Each vehicle agent stands for 8 cars. Roads are straight segments with no
  turn lanes. Drivers reroute only around closed roads, not around jams.

**Scenarios and assistant**
- **Model responses, not evidence.** Scenario results show how the simulator reacts to a change.
  The forecasts inside them come from models that never saw a closed road or adaptive signals.
- **The first deep branch is slow.** Scenarios can branch anywhere in a run, but the first one far
  into a run replays from the seed (~3.4 s per simulated day here) and writes the checkpoints that
  later ones reuse. A cold branch more than about 80 simulated days in would exceed the worker's
  5-minute job timeout. Any change to the simulation code invalidates every checkpoint, and they
  are not small: ~1.6 MB each, ~186 MB per 30 simulated days of one seed.
- **Run resume is still capped at 7 days.** A restarted simulation worker still replays its run from
  the seed, because it has no database access to read checkpoints.
- **Assistant answers are slow and limited.** City Intelligence takes 10–30 s per answer and reports
  what the data shows, not causes. Its grounding check catches invented numbers, but not wrong
  reasoning.

**Engineering**
- **No authentication or rate limiting.** Anyone who can reach the gateway can pause or reset the
  city, queue scenarios and use the assistant. It is not safe to expose to the internet as it is.
- **No high availability.**
  - The simulation and gateway run as single instances, and the gateway keeps its history in
    memory.
  - Redis and Prometheus don't persist data.
  - The Kubernetes setup is one local node.
- **Not deployed publicly.** It runs on Docker Compose or local Docker Desktop Kubernetes, and the
  deploy scripts are PowerShell, tested only on Windows.
- **Testing gaps.**
  - The web tests cover only the dashboard and the scenario form, against a mocked gateway. There
    are no end-to-end browser tests, and the map, charts and other pages are untested.
  - The 9 ML inference tests skip in CI, because the trained models are not in git. They run
    locally after `nexus-ml train all`.
  - The database tests skip locally unless `NEXUS_TEST_DATABASE_URL` is set (CI sets it).
  - The race detector runs only on the three Go packages that use goroutines.
  - There has been no load test with many users.
- **Accessibility.** Checked with scripts and by hand, not with screen-reader users. The map itself
  has no text equivalent beyond the inspector and the lists.

More detail is in
[docs/architecture.md § 12](docs/architecture.md#12-assumptions-and-limitations).
