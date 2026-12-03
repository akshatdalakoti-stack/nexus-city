import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";
import { ScenarioLab } from "@/components/scenarios/scenario-lab";
import { useLive } from "@/lib/store";
import type { City, Clock, Envelope, Telemetry } from "@/lib/types";
import { fixtures, mockGateway } from "@/test/gateway";

// The difference map needs WebGL (MapLibre); it is not under test here.
vi.mock("@/components/scenarios/diff-map", () => ({ DiffMap: () => null }));

function setup() {
  const fetchMock = mockGateway({
    "GET /api/scenarios": () => [],
    "GET /api/scenarios/queue": () => ({ waiting: 0, running: 0, consumers: 1 }),
    "POST /api/scenarios": () => fixtures.scenarioCreated,
    [`GET /api/scenarios/${fixtures.scenarioCreated.id}`]: () => fixtures.scenarioCreated,
  });
  act(() => {
    const live = useLive.getState();
    live.onRun(fixtures.telemetry.run_id);
    live.setCity(fixtures.city as unknown as City);
    live.onClock(fixtures.clock as unknown as Envelope<Clock>);
    live.onTelemetry(fixtures.telemetry as unknown as Envelope<Telemetry>);
  });
  render(<ScenarioLab />);
  return fetchMock;
}

/** The body of the POST /api/scenarios request, parsed. */
async function postedScenario(fetchMock: ReturnType<typeof mockGateway>) {
  await waitFor(() => expect(fetchMock.mock.calls.some(([, init]) => init?.method === "POST")).toBe(true));
  const [url, init] = fetchMock.mock.calls.find(([, init]) => init?.method === "POST")!;
  expect(url).toBe("http://localhost:8080/api/scenarios");
  return JSON.parse(init!.body as string);
}

beforeEach(() => {
  useLive.setState(useLive.getInitialState(), true);
});

test("a heatwave scenario submits its kind, parameters and duration", async () => {
  const fetchMock = setup();
  fireEvent.click(screen.getByRole("button", { name: /Heatwave/ }));
  fireEvent.click(screen.getByRole("button", { name: "3 h" }));
  fireEvent.click(screen.getByRole("button", { name: /Run experiment/ }));

  expect(await postedScenario(fetchMock)).toEqual({ kind: "heatwave", params: { temp_delta_c: 6 }, duration_min: 180 });
});

test("a road closure needs a road, then submits the chosen road ids", async () => {
  const fetchMock = setup();
  const run = screen.getByRole("button", { name: /Run experiment/ }) as HTMLButtonElement;
  expect(run.disabled).toBe(true); // road_closure is the default kind, with no road chosen yet

  fireEvent.change(screen.getByRole("textbox", { name: "Search roads" }), { target: { value: "R102" } });
  const road = fixtures.city.roads.find((r) => r.id === "R102")!;
  fireEvent.click(screen.getAllByRole("checkbox").find((c) => c.closest("label")?.textContent?.includes(road.id))!);
  expect(run.disabled).toBe(false);
  fireEvent.click(run);

  expect(await postedScenario(fetchMock)).toEqual({ kind: "road_closure", params: { road_ids: ["R102"] }, duration_min: 120 });
});
