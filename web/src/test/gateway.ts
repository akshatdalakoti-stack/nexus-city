// A fake gateway for component tests: canned REST responses (captured from
// a real gateway, see assistant/tests/fixtures) and a controllable WebSocket.
import { vi } from "vitest";
import city from "../../../assistant/tests/fixtures/city.json";
import clock from "../../../assistant/tests/fixtures/clock.json";
import scenarioCreated from "../../../assistant/tests/fixtures/scenario_created.json";
import telemetry from "../../../assistant/tests/fixtures/telemetry_latest.json";

export const fixtures = { city, clock, telemetry, scenarioCreated };

type Route = (init?: RequestInit) => unknown;

/** Replaces fetch with a router over gateway paths; unknown paths return 404. */
export function mockGateway(routes: Record<string, Route>) {
  const fetchMock = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(typeof input === "string" ? input : input instanceof URL ? input.href : input.url);
    const key = `${init?.method ?? "GET"} ${url.pathname}`;
    const route = routes[key];
    if (!route) return new Response(JSON.stringify({ error: `no mock for ${key}` }), { status: 404 });
    return new Response(JSON.stringify(route(init)), { status: 200, headers: { "Content-Type": "application/json" } });
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

/** A WebSocket the test drives by hand. */
export class FakeWebSocket {
  static instances: FakeWebSocket[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  constructor(public url: string) {
    FakeWebSocket.instances.push(this);
  }
  send() {}
  close() {}
  open() {
    this.onopen?.();
  }
  emit(msg: unknown) {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }
}
