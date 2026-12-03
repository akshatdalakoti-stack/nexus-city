package sim

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"sync"

	"nexuscity/internal/city"
	"nexuscity/internal/events"
	"nexuscity/internal/srcdigest"
)

// Snapshots: a canonical serialization of the complete engine state, so a
// run can be restored at tick S and continued, behaving bit for bit like an
// engine that was replayed from the seed. See docs/checkpointing.md.

// SnapshotSchema is the layout version of engineState. Bump it whenever the
// struct changes shape.
const SnapshotSchema = 1

//go:embed *.go
var sourceFS embed.FS

var codeVersion = sync.OnceValue(func() string {
	h := sha256.New()
	for _, part := range []string{srcdigest.Digest(sourceFS), city.SourceDigest(), events.SourceDigest(), city.Version} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "sim-" + hex.EncodeToString(h.Sum(nil))[:16]
})

// CodeVersion identifies the simulation code: a hash of the sim, city and
// events packages' source plus the city generator version. Any change to
// that code changes it, so snapshots from another build are rejected.
func CodeVersion() string { return codeVersion() }

// Engine fields that a snapshot stores (serializedFields) or that New
// rebuilds from the city (derivedFields). TestSnapshotCoversEveryEngineField
// fails if a field of Engine is in neither list.
var (
	serializedFields = []string{
		"Seed", "Tick", "sources", "vehicles", "nextVehID", "roads", "travelS",
		"envPhase", "weather", "pm", "stacks", "stations", "energy",
		"incidents", "incSeq", "calls", "callSeq", "surges", "releases",
		"alerts", "tripsRing", "acc", "latest", "outTelem", "outEvents",
		"lastRoadObs", "iv", "stats",
	}
	derivedFields = []string{
		"City", "popW", "jobW", "actW", "cellDist", "hospitals",
		"rTraffic", "rIncident", "rEnv", "rEnergy", "rFault", "rEmergency", "rAnomaly",
	}
)

type engineState struct {
	Schema        int                 `json:"schema"`
	Seed          int64               `json:"seed"`
	Tick          int64               `json:"tick"`
	RNG           [7][]byte           `json:"rng"` // PCG states, stream order
	Vehicles      []vehicleState      `json:"vehicles"`
	NextVehID     int64               `json:"next_vehicle_id"`
	Roads         []roadSnap          `json:"roads"`
	TravelS       []float64           `json:"travel_s"`
	EnvPhase      [8]float64          `json:"env_phase"`
	Weather       events.Weather      `json:"weather"`
	PM            []float64           `json:"pm"`
	Stacks        []stackSnap         `json:"stacks"`
	Stations      []stationSnap       `json:"stations"`
	Energy        []energySnap        `json:"energy"`
	Incidents     []incidentSnap      `json:"incidents"`
	IncSeq        int                 `json:"incident_seq"`
	Calls         []callSnap          `json:"calls"`
	CallSeq       int                 `json:"call_seq"`
	Surges        []disturbanceSnap   `json:"surges"`
	Releases      []disturbanceSnap   `json:"releases"`
	AlertsActive  []alertEntry        `json:"alerts_active"` // sorted by key
	AlertStreaks  []streakEntry       `json:"alert_streaks"` // sorted by key
	TripsRing     [60][2]int64        `json:"trips_ring"`    // {trips, tripSecs}
	Acc           accSnap             `json:"acc"`
	Latest        *events.Telemetry   `json:"latest"`
	LastRoadObs   []events.RoadObs    `json:"last_road_obs"`
	OutTelem      []*events.Telemetry `json:"out_telemetry"`
	OutEvents     []events.Event      `json:"out_events"`
	Interventions ivSnap              `json:"interventions"`
	Stats         Totals              `json:"stats"`
}

type vehicleState struct {
	ID         int64    `json:"id"`
	Route      [][3]int `json:"route"` // {Road, To, Dir}
	Leg        int      `json:"leg"`
	Pos        float64  `json:"pos"`
	Speed      float64  `json:"speed"`
	Waiting    bool     `json:"waiting"`
	OriginDist int      `json:"origin_district"`
	DestDist   int      `json:"dest_district"`
	Depart     int64    `json:"depart"`
}

type roadSnap struct {
	Count      [2]int     `json:"count"`
	Density    [2]float64 `json:"density"`
	Speed      [2]float64 `json:"speed"`
	LaneFactor float64    `json:"lane_factor"`
	Incident   int        `json:"incident"`
}

type stackSnap struct {
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	District int     `json:"district"`
}

type stationSnap struct {
	Facility   int     `json:"facility"`
	Cell       int     `json:"cell"`
	Status     string  `json:"status"`
	FaultUntil int64   `json:"fault_until"`
	Last       float64 `json:"last"`
}

type energySnap struct {
	AR     float64 `json:"ar"`
	Demand float64 `json:"demand"`
}

type incidentSnap struct {
	ID       int    `json:"id"`
	Road     int    `json:"road"`
	Severity string `json:"severity"`
	Start    int64  `json:"start"`
	End      int64  `json:"end"`
}

type callSnap struct {
	ID       int     `json:"id"`
	Tick     int64   `json:"tick"`
	District int     `json:"district"`
	Hospital int     `json:"hospital"`
	EtaS     float64 `json:"eta_s"`
}

type disturbanceSnap struct {
	Factor float64 `json:"factor"`
	End    int64   `json:"end"`
}

type alertEntry struct {
	Key   string       `json:"key"`
	Alert events.Alert `json:"alert"`
}

type streakEntry struct {
	Key string `json:"key"`
	N   int    `json:"n"`
}

type accSnap struct {
	Steps    int       `json:"steps"`
	Flow     []float64 `json:"flow"`
	Cong     []float64 `json:"cong"`
	Speed    []float64 `json:"speed"`
	Queue    []float64 `json:"queue"`
	QueueNS  []float64 `json:"queue_ns"`
	Trips    int       `json:"trips"`
	TripSecs int64     `json:"trip_secs"`
}

type ivSnap struct {
	Closed       []bool    `json:"closed"`
	AnyClosed    bool      `json:"any_closed"`
	DemandFactor float64   `json:"demand_factor"`
	Adaptive     bool      `json:"adaptive"`
	GreenNS      []int     `json:"green_ns"`
	Emission     []float64 `json:"emission"`
	TempDelta    float64   `json:"temp_delta"`
}

// Snapshot serializes the complete engine state as canonical JSON: the same
// state always gives the same bytes. Maps are written as slices sorted by
// key, floats in the shortest form that parses back to the same bits. It
// fails rather than round a value it cannot represent (NaN or ±Inf).
func (e *Engine) Snapshot() ([]byte, error) {
	s := engineState{
		Schema: SnapshotSchema, Seed: e.Seed, Tick: e.Tick,
		NextVehID: e.nextVehID, TravelS: e.travelS, EnvPhase: e.envPhase, Weather: e.weather,
		PM: e.pm, IncSeq: e.incSeq, CallSeq: e.callSeq,
		Latest: e.latest, LastRoadObs: e.lastRoadObs, OutTelem: e.outTelem, OutEvents: e.outEvents,
		Stats: e.stats,
	}
	for i, src := range e.sources {
		b, err := src.MarshalBinary()
		if err != nil {
			return nil, fmt.Errorf("rng %d: %w", i, err)
		}
		s.RNG[i] = b
	}
	s.Vehicles = make([]vehicleState, len(e.vehicles))
	for i, v := range e.vehicles {
		route := make([][3]int, len(v.route))
		for j, l := range v.route {
			route[j] = [3]int{l.Road, l.To, l.Dir}
		}
		s.Vehicles[i] = vehicleState{ID: v.id, Route: route, Leg: v.leg, Pos: v.pos, Speed: v.speed, Waiting: v.waiting,
			OriginDist: v.originDist, DestDist: v.destDist, Depart: v.depart}
	}
	s.Roads = make([]roadSnap, len(e.roads))
	for i, r := range e.roads {
		s.Roads[i] = roadSnap{Count: r.count, Density: r.density, Speed: r.speed, LaneFactor: r.laneFactor, Incident: r.incident}
	}
	for _, st := range e.stacks {
		s.Stacks = append(s.Stacks, stackSnap{X: st.x, Y: st.y, District: st.district})
	}
	for _, st := range e.stations {
		s.Stations = append(s.Stations, stationSnap{Facility: st.facility, Cell: st.cell, Status: st.status, FaultUntil: st.faultUntil, Last: st.last})
	}
	for _, en := range e.energy {
		s.Energy = append(s.Energy, energySnap{AR: en.ar, Demand: en.demand})
	}
	for _, in := range e.incidents {
		s.Incidents = append(s.Incidents, incidentSnap{ID: in.id, Road: in.road, Severity: in.severity, Start: in.start, End: in.end})
	}
	for _, c := range e.calls {
		s.Calls = append(s.Calls, callSnap{ID: c.id, Tick: c.tick, District: c.district, Hospital: c.hospital, EtaS: c.etaS})
	}
	for _, d := range e.surges {
		s.Surges = append(s.Surges, disturbanceSnap{Factor: d.factor, End: d.end})
	}
	for _, d := range e.releases {
		s.Releases = append(s.Releases, disturbanceSnap{Factor: d.factor, End: d.end})
	}
	for _, k := range sortedKeys(e.alerts.active) {
		s.AlertsActive = append(s.AlertsActive, alertEntry{Key: k, Alert: *e.alerts.active[k]})
	}
	for _, k := range sortedKeys(e.alerts.streak) {
		s.AlertStreaks = append(s.AlertStreaks, streakEntry{Key: k, N: e.alerts.streak[k]})
	}
	for i, m := range e.tripsRing {
		s.TripsRing[i] = [2]int64{int64(m.trips), m.tripSecs}
	}
	s.Acc = accSnap{Steps: e.acc.steps, Flow: e.acc.flow, Cong: e.acc.cong, Speed: e.acc.speed,
		Queue: e.acc.queue, QueueNS: e.acc.queueNS, Trips: e.acc.trips, TripSecs: e.acc.tripSecs}
	s.Interventions = ivSnap{Closed: e.iv.closed, AnyClosed: e.iv.anyClosed, DemandFactor: e.iv.demandFactor,
		Adaptive: e.iv.adaptive, GreenNS: e.iv.greenNS, Emission: e.iv.emission, TempDelta: e.iv.tempDelta}
	return json.Marshal(s)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Restore rebuilds an engine from a snapshot of a run of city c. The result
// behaves exactly like the engine the snapshot was taken from.
func Restore(c *city.City, data []byte) (*Engine, error) {
	var s engineState
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("decode snapshot: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode snapshot: trailing data")
	}
	if s.Schema != SnapshotSchema {
		return nil, fmt.Errorf("snapshot schema %d, this build reads %d", s.Schema, SnapshotSchema)
	}
	if s.Seed != c.Seed {
		return nil, fmt.Errorf("snapshot is for seed %d, city is seed %d", s.Seed, c.Seed)
	}
	if err := s.check(c); err != nil {
		return nil, fmt.Errorf("snapshot does not fit the city: %w", err)
	}

	e := New(c) // derived fields; every serialized field is overwritten below
	e.Tick = s.Tick
	for i := range e.sources {
		if err := e.sources[i].UnmarshalBinary(s.RNG[i]); err != nil {
			return nil, fmt.Errorf("rng %d: %w", i, err)
		}
	}
	e.bindRandom()

	e.vehicles = make([]*vehicle, len(s.Vehicles))
	for i, v := range s.Vehicles {
		route := make([]city.Link, len(v.Route))
		for j, l := range v.Route {
			route[j] = city.Link{Road: l[0], To: l[1], Dir: l[2]}
		}
		e.vehicles[i] = &vehicle{id: v.ID, route: route, leg: v.Leg, pos: v.Pos, speed: v.Speed, waiting: v.Waiting,
			originDist: v.OriginDist, destDist: v.DestDist, depart: v.Depart}
	}
	e.nextVehID = s.NextVehID
	for i, r := range s.Roads {
		e.roads[i] = roadState{count: r.Count, density: r.Density, speed: r.Speed, laneFactor: r.LaneFactor, incident: r.Incident}
	}
	e.travelS = s.TravelS
	e.envPhase = s.EnvPhase
	e.weather = s.Weather
	e.pm = s.PM
	e.stacks = nil
	for _, st := range s.Stacks {
		e.stacks = append(e.stacks, stack{x: st.X, y: st.Y, district: st.District})
	}
	e.stations = nil
	for _, st := range s.Stations {
		e.stations = append(e.stations, stationState{facility: st.Facility, cell: st.Cell, status: st.Status, faultUntil: st.FaultUntil, last: st.Last})
	}
	e.energy = make([]energyState, len(s.Energy))
	for i, en := range s.Energy {
		e.energy[i] = energyState{ar: en.AR, demand: en.Demand}
	}
	e.incidents = nil
	for _, in := range s.Incidents {
		e.incidents = append(e.incidents, &incident{id: in.ID, road: in.Road, severity: in.Severity, start: in.Start, end: in.End})
	}
	e.incSeq = s.IncSeq
	e.calls = nil
	for _, cl := range s.Calls {
		e.calls = append(e.calls, call{id: cl.ID, tick: cl.Tick, district: cl.District, hospital: cl.Hospital, etaS: cl.EtaS})
	}
	e.callSeq = s.CallSeq
	e.surges = make([]disturbance, len(s.Surges))
	for i, d := range s.Surges {
		e.surges[i] = disturbance{factor: d.Factor, end: d.End}
	}
	e.releases = make([]disturbance, len(s.Releases))
	for i, d := range s.Releases {
		e.releases[i] = disturbance{factor: d.Factor, end: d.End}
	}
	e.alerts = newAlertBook()
	for _, a := range s.AlertsActive {
		al := a.Alert
		e.alerts.active[a.Key] = &al
	}
	for _, st := range s.AlertStreaks {
		e.alerts.streak[st.Key] = st.N
	}
	for i, m := range s.TripsRing {
		e.tripsRing[i] = tripMinute{trips: int(m[0]), tripSecs: m[1]}
	}
	e.acc = minuteAcc{steps: s.Acc.Steps, flow: s.Acc.Flow, cong: s.Acc.Cong, speed: s.Acc.Speed,
		queue: s.Acc.Queue, queueNS: s.Acc.QueueNS, trips: s.Acc.Trips, tripSecs: s.Acc.TripSecs}
	e.latest, e.lastRoadObs = s.Latest, s.LastRoadObs
	e.outTelem, e.outEvents = s.OutTelem, s.OutEvents
	// Re-link the objects that share memory in a live engine: the latest
	// observation is also the last queued one, and its road list is the
	// last closed minute's road observations.
	if n := len(e.outTelem); n > 0 && e.latest != nil && e.outTelem[n-1].Tick == e.latest.Tick {
		e.latest = e.outTelem[n-1]
	}
	if e.latest != nil && reflect.DeepEqual(e.latest.Roads, e.lastRoadObs) {
		e.lastRoadObs = e.latest.Roads
	}
	e.iv = interventionState{closed: s.Interventions.Closed, anyClosed: s.Interventions.AnyClosed,
		demandFactor: s.Interventions.DemandFactor, adaptive: s.Interventions.Adaptive,
		greenNS: s.Interventions.GreenNS, emission: s.Interventions.Emission, tempDelta: s.Interventions.TempDelta}
	e.stats = s.Stats
	return e, nil
}

// check rejects a snapshot whose shape does not match the city, so a bad
// snapshot fails here instead of panicking later inside Step.
func (s *engineState) check(c *city.City) error {
	nr, nn, nd := len(c.Roads), len(c.Nodes), len(c.Districts)
	cells := c.Grid.Cols * c.Grid.Rows
	for _, l := range []struct {
		name      string
		got, want int
	}{
		{"roads", len(s.Roads), nr}, {"travel_s", len(s.TravelS), nr}, {"pm", len(s.PM), cells},
		{"energy", len(s.Energy), nd}, {"surges", len(s.Surges), nd}, {"releases", len(s.Releases), len(s.Stacks)},
		{"acc.flow", len(s.Acc.Flow), nr}, {"acc.cong", len(s.Acc.Cong), nr}, {"acc.speed", len(s.Acc.Speed), nr},
		{"acc.queue", len(s.Acc.Queue), nn}, {"acc.queue_ns", len(s.Acc.QueueNS), nn},
		{"interventions.closed", len(s.Interventions.Closed), nr}, {"interventions.green_ns", len(s.Interventions.GreenNS), nn},
		{"interventions.emission", len(s.Interventions.Emission), nd},
	} {
		if l.got != l.want {
			return fmt.Errorf("%s has %d entries, want %d", l.name, l.got, l.want)
		}
	}
	for _, v := range s.Vehicles {
		if v.Leg < 0 || v.Leg >= len(v.Route) {
			return fmt.Errorf("vehicle %d: leg %d outside its route", v.ID, v.Leg)
		}
		for _, l := range v.Route {
			if l[0] < 0 || l[0] >= nr || l[1] < 0 || l[1] >= nn || l[2] < 0 || l[2] > 1 {
				return fmt.Errorf("vehicle %d: route link %v outside the city", v.ID, l)
			}
		}
	}
	for _, in := range s.Incidents {
		if in.Road < 0 || in.Road >= nr {
			return fmt.Errorf("incident %d on road %d outside the city", in.ID, in.Road)
		}
	}
	return nil
}
