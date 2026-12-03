import { act, render, screen } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";
import { LiveProvider } from "@/components/live-provider";
import { Overview } from "@/components/overview/overview";
import { FakeWebSocket, fixtures, mockGateway } from "@/test/gateway";

beforeEach(() => {
  FakeWebSocket.instances = [];
  vi.stubGlobal("WebSocket", FakeWebSocket);
});

test("the dashboard waits for data, then renders live telemetry from the gateway", async () => {
  const fetchMock = mockGateway({
    "GET /api/city": () => fixtures.city,
    "GET /api/events": () => [],
    "GET /api/history/city/nexus": () => ({ kind: "city", id: "nexus", minutes: 360, points: [] }),
    "GET /api/runtime": () => {
      throw new Error("not needed");
    },
  });

  render(
    <LiveProvider>
      <Overview />
    </LiveProvider>,
  );
  expect(screen.getByText(/Waiting for the first telemetry/)).toBeTruthy();

  const ws = FakeWebSocket.instances[0];
  expect(ws.url).toBe("ws://localhost:8080/ws");
  await act(async () => {
    ws.open();
    ws.emit({ type: "hello", data: { run_id: fixtures.telemetry.run_id, version: "test" } });
    ws.emit({ type: "clock", data: fixtures.clock });
    ws.emit({ type: "telemetry", data: fixtures.telemetry });
  });

  // The city is loaded over REST once the run is known; then the page renders.
  expect(await screen.findByRole("heading", { name: "Overview" })).toBeTruthy();
  expect(fetchMock).toHaveBeenCalledWith("http://localhost:8080/api/city", expect.anything());
  const s = fixtures.telemetry.payload.summary;
  expect(screen.getByText("Vehicles on network")).toBeTruthy();
  expect(screen.getByText(s.vehicles.toLocaleString("en-US"))).toBeTruthy(); // 14,352
  expect(screen.getByText(Math.round(s.demand_mw).toLocaleString("en-US"))).toBeTruthy(); // grid demand, MW
  expect(screen.queryByText(/Waiting for the first telemetry/)).toBeNull();
});

test("the dashboard says when the gateway is offline", async () => {
  mockGateway({});
  render(
    <LiveProvider>
      <Overview />
    </LiveProvider>,
  );
  await act(async () => FakeWebSocket.instances[0].onclose?.());
  expect(screen.getByText(/The gateway is offline/)).toBeTruthy();
});
