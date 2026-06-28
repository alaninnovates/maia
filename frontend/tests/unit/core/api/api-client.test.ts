import { afterEach, expect, test, rs } from "@rstest/core";

import {
  clearReconnectRun,
  getAPIClient,
  isInactiveRunStreamError,
} from "@/core/api/api-client";

import { MaiaClient } from "@/core/protocol/client";

function makeSessionStorage() {
  const values = new Map<string, string>();
  return {
    getItem: rs.fn((key: string) => values.get(key) ?? null),
    removeItem: rs.fn((key: string) => {
      values.delete(key);
    }),
    setItem: rs.fn((key: string, value: string) => {
      values.set(key, value);
    }),
  };
}

afterEach(() => {
  rs.unstubAllGlobals();
});

test("identifies inactive run stream errors", () => {
  const error = Object.assign(
    new Error(
      'HTTP 409: {"detail":"Run run-1 is not active on this worker and cannot be streamed"}',
    ),
    { status: 409 },
  );

  expect(isInactiveRunStreamError(error)).toBe(true);
});

test("does not classify unrelated conflict errors as inactive streams", () => {
  const error = Object.assign(new Error("HTTP 409: run is still active"), {
    status: 409,
  });

  expect(isInactiveRunStreamError(error)).toBe(false);
});

test("clears matching reconnect metadata", () => {
  const sessionStorage = makeSessionStorage();
  sessionStorage.setItem("lg:stream:thread-1", "run-1");
  rs.stubGlobal("window", { sessionStorage });

  clearReconnectRun("thread-1", "run-1");

  expect(sessionStorage.removeItem).toHaveBeenCalledWith("lg:stream:thread-1");
});

test("keeps newer reconnect metadata", () => {
  const sessionStorage = makeSessionStorage();
  sessionStorage.setItem("lg:stream:thread-1", "newer-run");
  rs.stubGlobal("window", { sessionStorage });

  clearReconnectRun("thread-1", "stale-run");

  expect(sessionStorage.removeItem).not.toHaveBeenCalled();
});

test("ignores reconnect metadata storage access failures", () => {
  rs.stubGlobal("window", {
    get sessionStorage() {
      throw new DOMException("Blocked", "SecurityError");
    },
  });

  expect(() => clearReconnectRun("thread-1", "run-1")).not.toThrow();
});

test("joinStream throws on 409 inactive run", async () => {
  const sessionStorage = makeSessionStorage();
  sessionStorage.setItem("lg:stream:thread-1", "run-1");
  rs.stubGlobal("window", {
    location: { origin: "http://localhost:3000" },
    sessionStorage,
  });
  rs.stubGlobal(
    "fetch",
    rs.fn(async () => {
      return new Response(
        JSON.stringify({
          detail:
            "Run run-1 is not active on this worker and cannot be streamed",
        }),
        { status: 409 },
      );
    }),
  );

  // The MaiaClient's joinStream throws on non-OK responses.
  await expect(
    getAPIClient(true).runs.joinStream("thread-1", "run-1").next(),
  ).rejects.toThrow("not active on this worker");
});

test("joinStream throws on other streaming errors", async () => {
  const sessionStorage = makeSessionStorage();
  sessionStorage.setItem("lg:stream:thread-1", "run-1");
  rs.stubGlobal("window", {
    location: { origin: "http://localhost:3000" },
    sessionStorage,
  });
  rs.stubGlobal(
    "fetch",
    rs.fn(async () => {
      return new Response(JSON.stringify({ detail: "run is still active" }), {
        status: 409,
      });
    }),
  );

  await expect(
    getAPIClient(true).runs.joinStream("thread-1", "run-1").next(),
  ).rejects.toThrow("run is still active");
});

test("joinStream extracts error from plain-text response (Go http.Error)", async () => {
  const sessionStorage = makeSessionStorage();
  sessionStorage.setItem("lg:stream:thread-1", "run-1");
  rs.stubGlobal("window", {
    location: { origin: "http://localhost:3000" },
    sessionStorage,
  });
  // Go's http.Error writes plain text, not JSON.
  rs.stubGlobal(
    "fetch",
    rs.fn(async () => {
      return new Response(
        "Run run-1 is not active on this worker and cannot be streamed",
        { status: 409, headers: { "Content-Type": "text/plain" } },
      );
    }),
  );

  await expect(
    getAPIClient(true).runs.joinStream("thread-1", "run-1").next(),
  ).rejects.toThrow("not active on this worker");
});

test("threads.create sends thread_id when threadId is provided", async () => {
  rs.stubGlobal("window", {
    location: { origin: "http://localhost:3000" },
  });

  const fetchSpy = rs.fn(async (url: string, init: RequestInit) => {
    const body = JSON.parse(init.body as string);
    // Verify thread_id is sent in snake_case, not camelCase
    expect(body.thread_id).toBe("my-custom-thread-id");
    expect(body.threadId).toBeUndefined();
    expect(body.metadata).toEqual({});
    return new Response(
      JSON.stringify({
        thread_id: "my-custom-thread-id",
        created_at: "2026-01-01T00:00:00.000Z",
        updated_at: "2026-01-01T00:00:00.000Z",
        metadata: {},
        status: "idle",
        values: { messages: [] },
        interrupts: {},
      }),
      { status: 201 },
    );
  });
  rs.stubGlobal("fetch", fetchSpy);

  const client = new MaiaClient({ baseUrl: "" });
  const thread = await client.threads.create({
    threadId: "my-custom-thread-id",
  });
  expect(thread.thread_id).toBe("my-custom-thread-id");
  expect(fetchSpy).toHaveBeenCalledTimes(1);
});

test("threads.create omits thread_id when threadId is not provided", async () => {
  rs.stubGlobal("window", {
    location: { origin: "http://localhost:3000" },
  });

  const fetchSpy = rs.fn(async (_url: string, init: RequestInit) => {
    const body = JSON.parse(init.body as string);
    expect(body.thread_id).toBeUndefined();
    expect(body.metadata).toEqual({});
    return new Response(
      JSON.stringify({
        thread_id: "thread-auto-generated",
        created_at: "2026-01-01T00:00:00.000Z",
        updated_at: "2026-01-01T00:00:00.000Z",
        metadata: {},
        status: "idle",
        values: { messages: [] },
        interrupts: {},
      }),
      { status: 201 },
    );
  });
  rs.stubGlobal("fetch", fetchSpy);

  const client = new MaiaClient({ baseUrl: "" });
  const thread = await client.threads.create();
  expect(thread.thread_id).toBe("thread-auto-generated");
  expect(fetchSpy).toHaveBeenCalledTimes(1);
});
