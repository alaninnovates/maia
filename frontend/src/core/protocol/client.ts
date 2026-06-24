/**
 * MaiaClient — a lightweight REST + SSE client for the Maia Gateway API.
 *
 * Targets the gateway's native `/api/*` routes directly and includes CSRF
 * protection and credential handling.
 */

import { readCsrfCookie } from "@/core/api/fetcher";

import type {
  MaiaRun,
  MaiaThread,
  MaiaThreadState,
  ThreadSearchParams,
} from "./types";

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

export interface MaiaClientConfig {
  /** Base URL for the gateway API (e.g. "" for same-origin or "http://localhost:8002"). */
  baseUrl: string;
  /** Hook called before each request; can modify the RequestInit. */
  onRequest?: (url: URL, init: RequestInit) => RequestInit | Promise<RequestInit>;
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function joinPath(base: string, path: string): string {
  const normalizedBase = base.replace(/\/+$/, "");
  const normalizedPath = path.startsWith("/") ? path : `/${path}`;
  return `${normalizedBase}${normalizedPath}`;
}

/** HTTP methods that require CSRF protection. */
const STATE_CHANGING_METHODS = new Set(["POST", "PUT", "DELETE", "PATCH"]);

function isStateChangingMethod(method: string): boolean {
  return STATE_CHANGING_METHODS.has(method.toUpperCase());
}

/**
 * Extract a human-readable error message from an error Response.
 * Reads the body once as text, then tries to parse it as JSON
 * (looking for a `detail` field). Falls back to the raw text or
 * HTTP status text.
 */
async function extractErrorMessage(response: Response): Promise<string> {
  const fallback = `HTTP ${response.status}: ${response.statusText}`;
  let body: string;
  try {
    body = await response.text();
  } catch {
    return fallback;
  }
  if (!body) return fallback;
  try {
    const data = JSON.parse(body);
    if (typeof data?.detail === "string") return data.detail;
  } catch {
    // Not JSON — use the raw text (e.g. Go's http.Error writes text/plain).
  }
  return body || fallback;
}

// ---------------------------------------------------------------------------
// SSE types
// ---------------------------------------------------------------------------

export interface SSEEvent {
  event: string;
  data: string;
  id?: string;
}

/**
 * Parse an SSE stream from a ReadableStream<Uint8Array>.
 * Yields individual SSE events as they are parsed.
 */
export async function* parseSSEStream(
  reader: ReadableStreamDefaultReader<Uint8Array>,
): AsyncGenerator<SSEEvent> {
  const decoder = new TextDecoder();
  let buffer = "";
  let currentEvent = "";
  let currentData = "";
  let currentId: string | undefined;

  while (true) {
    const { done, value } = await reader.read();
    if (done) break;

    buffer += decoder.decode(value, { stream: true });

    // SSE lines are separated by \n. Events are separated by blank lines (\n\n).
    const lines = buffer.split("\n");
    // Keep the last (potentially incomplete) line in the buffer.
    buffer = lines.pop() ?? "";

    for (const line of lines) {
      if (line === "") {
        // End of event — emit if we have data.
        if (currentEvent || currentData) {
          yield {
            event: currentEvent || "message",
            data: currentData,
            id: currentId,
          };
          currentEvent = "";
          currentData = "";
          currentId = undefined;
        }
      } else if (line.startsWith("event:")) {
        currentEvent = line.slice(6).trim();
      } else if (line.startsWith("data:")) {
        // Data fields can be multi-line; join with newline.
        if (currentData) {
          currentData += "\n" + line.slice(5).trimStart();
        } else {
          currentData = line.slice(5).trimStart();
        }
      } else if (line.startsWith("id:")) {
        currentId = line.slice(3).trim();
      }
      // Ignore "retry:" and unknown fields.
    }
  }

  // Flush any remaining buffered data.
  if (buffer) {
    const remainingLines = buffer.split("\n");
    for (const line of remainingLines) {
      if (line.startsWith("event:")) {
        currentEvent = line.slice(6).trim();
      } else if (line.startsWith("data:")) {
        if (currentData) {
          currentData += "\n" + line.slice(5).trimStart();
        } else {
          currentData = line.slice(5).trimStart();
        }
      } else if (line.startsWith("id:")) {
        currentId = line.slice(3).trim();
      }
    }
  }

  if (currentEvent || currentData) {
    yield {
      event: currentEvent || "message",
      data: currentData,
      id: currentId,
    };
  }
}

// ---------------------------------------------------------------------------
// Threads sub-client
// ---------------------------------------------------------------------------

export class MaiaThreadsClient {
  constructor(
    private readonly baseUrl: string,
    private readonly doFetch: MaiaClient["doFetch"],
  ) {}

  /**
   * Search / list threads.
   */
  async search<V extends Record<string, unknown> = Record<string, unknown>>(
    params?: ThreadSearchParams,
  ): Promise<MaiaThread<V>[]> {
    const query: Record<string, string> = {};
    if (params) {
      if (params.limit !== undefined) query.limit = String(params.limit);
      if (params.offset !== undefined) query.offset = String(params.offset);
      if (params.sortBy) query.sort_by = params.sortBy;
      if (params.sortOrder) query.sort_order = params.sortOrder;
      if (params.status) query.status = params.status;
      if (params.select?.length) query.select = params.select.join(",");
      if (params.ids?.length) query.ids = JSON.stringify(params.ids);
      if (params.metadata) query.metadata = JSON.stringify(params.metadata);
      if (params.values) query.values = JSON.stringify(params.values);
    }
    return this.doFetch<MaiaThread<V>[]>(
      joinPath(this.baseUrl, "/api/threads/search"),
      { method: "GET" },
      query,
    );
  }

  /**
   * Get a thread by ID.
   */
  async get<V extends Record<string, unknown> = Record<string, unknown>>(
    threadId: string,
  ): Promise<MaiaThread<V>> {
    return this.doFetch<MaiaThread<V>>(
      joinPath(this.baseUrl, `/api/threads/${encodeURIComponent(threadId)}`),
      { method: "GET" },
    );
  }

  /**
   * Create a new thread.
   * If threadId is provided, the server will create the thread with that ID.
   */
  async create<V extends Record<string, unknown> = Record<string, unknown>>(
    payload?: {
      metadata?: Record<string, unknown>;
      threadId?: string;
    },
  ): Promise<MaiaThread<V>> {
    const body: Record<string, unknown> = {
      metadata: payload?.metadata ?? {},
    };
    if (payload?.threadId) {
      body.thread_id = payload.threadId;
    }
    return this.doFetch<MaiaThread<V>>(
      joinPath(this.baseUrl, "/api/threads"),
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      },
    );
  }

  /**
   * Update a thread's metadata.
   */
  async update(
    threadId: string,
    payload?: { metadata?: Record<string, unknown> },
  ): Promise<MaiaThread> {
    return this.doFetch<MaiaThread>(
      joinPath(this.baseUrl, `/api/threads/${encodeURIComponent(threadId)}`),
      {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload ?? {}),
      },
    );
  }

  /**
   * Delete a thread.
   */
  async delete(threadId: string): Promise<void> {
    await this.doFetch<void>(
      joinPath(this.baseUrl, `/api/threads/${encodeURIComponent(threadId)}`),
      { method: "DELETE" },
    );
  }

  /**
   * Get the current state of a thread.
   */
  async getState<V extends Record<string, unknown> = Record<string, unknown>>(
    threadId: string,
  ): Promise<MaiaThreadState<V>> {
    return this.doFetch<MaiaThreadState<V>>(
      joinPath(this.baseUrl, `/api/threads/${encodeURIComponent(threadId)}/state`),
      { method: "GET" },
    );
  }

  /**
   * Update the state of a thread.
   */
  async updateState<V extends Record<string, unknown> = Record<string, unknown>>(
    threadId: string,
    options: { values: V; checkpoint?: Record<string, unknown> },
  ): Promise<{ configurable: Record<string, unknown> }> {
    return this.doFetch<{ configurable: Record<string, unknown> }>(
      joinPath(this.baseUrl, `/api/threads/${encodeURIComponent(threadId)}/state`),
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(options),
      },
    );
  }

  /**
   * Get the state history of a thread.
   */
  async getHistory<V extends Record<string, unknown> = Record<string, unknown>>(
    threadId: string,
    options?: { limit?: number },
  ): Promise<MaiaThreadState<V>[]> {
    const query: Record<string, string> = {};
    if (options?.limit !== undefined) query.limit = String(options.limit);
    return this.doFetch<MaiaThreadState<V>[]>(
      joinPath(this.baseUrl, `/api/threads/${encodeURIComponent(threadId)}/history`),
      { method: "GET" },
      query,
    );
  }
}

// ---------------------------------------------------------------------------
// Runs sub-client
// ---------------------------------------------------------------------------

export class MaiaRunsClient {
  constructor(
    private readonly baseUrl: string,
    private readonly doFetch: MaiaClient["doFetch"],
  ) {}

  /**
   * List runs for a thread.
   */
  async list(threadId: string, options?: { limit?: number; offset?: number }): Promise<MaiaRun[]> {
    const query: Record<string, string> = {};
    if (options?.limit !== undefined) query.limit = String(options.limit);
    if (options?.offset !== undefined) query.offset = String(options.offset);
    return this.doFetch<MaiaRun[]>(
      joinPath(this.baseUrl, `/api/threads/${encodeURIComponent(threadId)}/runs`),
      { method: "GET" },
      query,
    );
  }

  /**
   * Get a single run by ID.
   */
  async get(threadId: string, runId: string): Promise<MaiaRun> {
    return this.doFetch<MaiaRun>(
      joinPath(
        this.baseUrl,
        `/api/threads/${encodeURIComponent(threadId)}/runs/${encodeURIComponent(runId)}`,
      ),
      { method: "GET" },
    );
  }

  /**
   * Cancel a running run.
   */
  async cancel(
    threadId: string,
    runId: string,
    wait?: boolean,
    action?: string,
  ): Promise<void> {
    await this.doFetch<void>(
      joinPath(
        this.baseUrl,
        `/api/threads/${encodeURIComponent(threadId)}/runs/${encodeURIComponent(runId)}/cancel`,
      ),
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ wait: wait ?? false, action: action ?? "interrupt" }),
      },
    );
  }

  /**
   * Stream a new run — returns an async generator of SSE events.
   *
   * This sends a POST to `/api/threads/{id}/runs/stream` and parses
   * the SSE response from the gateway.
   */
  async *stream(
    threadId: string,
    assistantId: string,
    payload?: Record<string, unknown>,
    signal?: AbortSignal,
  ): AsyncGenerator<SSEEvent> {
    const url = joinPath(
      this.baseUrl,
      `/api/threads/${encodeURIComponent(threadId)}/runs/stream`,
    );

    const body: Record<string, unknown> = {
      assistant_id: assistantId,
      input: payload?.input ?? null,
      ...payload,
    };

    const init = this.buildStreamInit(body, signal);
    const response = await this.doStreamFetch(url, init);

    const reader = response.body!.getReader();
    try {
      yield* parseSSEStream(reader);
    } finally {
      reader.releaseLock();
    }
  }

  /**
   * Join (reconnect to) an existing run's stream.
   *
   * Returns an async generator of SSE events from the gateway.
   * In the current MVP gateway, this returns 409 for completed runs.
   */
  async *joinStream(
    threadId: string,
    runId: string,
    options?: {
      signal?: AbortSignal;
      lastEventId?: string;
    },
  ): AsyncGenerator<SSEEvent> {
    const url = joinPath(
      this.baseUrl,
      `/api/threads/${encodeURIComponent(threadId)}/runs/${encodeURIComponent(runId)}/stream`,
    );

    const headers: Record<string, string> = {};
    if (options?.lastEventId) {
      headers["Last-Event-ID"] = options.lastEventId;
    }

    const init: RequestInit = {
      method: "GET",
      headers,
      signal: options?.signal,
      credentials: "include",
    };

    const response = await this.doStreamFetch(url, init);
    const reader = response.body!.getReader();
    try {
      yield* parseSSEStream(reader);
    } finally {
      reader.releaseLock();
    }
  }

  /**
   * Build the RequestInit for a streaming POST request.
   */
  private buildStreamInit(
    body: Record<string, unknown>,
    signal?: AbortSignal,
  ): RequestInit {
    const headers: Record<string, string> = {
      "Content-Type": "application/json",
      Accept: "text/event-stream",
    };

    // Inject CSRF token for POST requests.
    const csrfToken = readCsrfCookie();
    if (csrfToken) {
      headers["X-CSRF-Token"] = csrfToken;
    }

    return {
      method: "POST",
      headers,
      body: JSON.stringify(body),
      credentials: "include",
      signal,
    };
  }

  /**
   * Execute a streaming fetch and validate the response.
   */
  private async doStreamFetch(url: string, init: RequestInit): Promise<Response> {
    const response = await globalThis.fetch(url, init);

    if (!response.ok) {
      const errorMessage = await extractErrorMessage(response);
      const error = new Error(errorMessage);
      (error as unknown as Record<string, unknown>).status = response.status;
      throw error;
    }

    const contentType = response.headers.get("content-type") ?? "";
    if (!contentType.includes("text/event-stream")) {
      throw new Error(
        `Expected text/event-stream response, got: ${contentType}`,
      );
    }

    return response;
  }
}

// ---------------------------------------------------------------------------
// MaiaClient — top-level client
// ---------------------------------------------------------------------------

export class MaiaClient {
  readonly threads: MaiaThreadsClient;
  readonly runs: MaiaRunsClient;

  private readonly baseUrl: string;
  private readonly onRequest?: MaiaClientConfig["onRequest"];

  constructor(config: MaiaClientConfig) {
    this.baseUrl = config.baseUrl.replace(/\/+$/, "");
    this.onRequest = config.onRequest;
    this.threads = new MaiaThreadsClient(this.baseUrl, this.doFetch.bind(this));
    this.runs = new MaiaRunsClient(this.baseUrl, this.doFetch.bind(this));
  }

  /**
   * Central fetch helper with CSRF and credential injection.
   */
  async doFetch<T>(
    url: string,
    init: RequestInit,
    params?: Record<string, string>,
  ): Promise<T> {
    // Build URL with query params.
    let fullUrl = url;
    if (params && Object.keys(params).length > 0) {
      const searchParams = new URLSearchParams(params);
      const separator = fullUrl.includes("?") ? "&" : "?";
      fullUrl = `${fullUrl}${separator}${searchParams.toString()}`;
    }

    // Build headers.
    const headers = new Headers(init.headers);

    // Add Content-Type for JSON requests if not already set.
    if (
      init.body &&
      !headers.has("Content-Type") &&
      isStateChangingMethod(init.method ?? "GET")
    ) {
      headers.set("Content-Type", "application/json");
    }

    // Inject CSRF token for state-changing methods.
    if (isStateChangingMethod(init.method ?? "GET")) {
      const csrfToken = readCsrfCookie();
      if (csrfToken && !headers.has("X-CSRF-Token")) {
        headers.set("X-CSRF-Token", csrfToken);
      }
    }

    let finalInit: RequestInit = {
      ...init,
      headers,
      credentials: "include",
    };

    // Apply onRequest hook.
    if (this.onRequest) {
      const urlObj = new URL(fullUrl, "http://localhost");
      finalInit = await this.onRequest(urlObj, finalInit);
    }

    const response = await globalThis.fetch(fullUrl, finalInit);

    // Handle error responses.
    if (!response.ok) {
      const errorMessage = await extractErrorMessage(response);
      const error = new Error(errorMessage);
      (error as unknown as Record<string, unknown>).status = response.status;
      throw error;
    }

    // 204 No Content or DELETE with empty body.
    if (response.status === 204 || init.method === "DELETE") {
      return undefined as T;
    }

    return response.json() as Promise<T>;
  }
}
