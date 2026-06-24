"use client";

import { getBackendBaseURL, getMockBaseURL } from "@/core/config";
import { MaiaClient } from "@/core/protocol/client";

export function isInactiveRunStreamError(error: unknown): boolean {
  const status =
    typeof error === "object" && error !== null
      ? Reflect.get(error, "status")
      : undefined;
  const message =
    typeof error === "string"
      ? error
      : error instanceof Error
        ? error.message
        : typeof error === "object" && error !== null
          ? String(Reflect.get(error, "message") ?? "")
          : "";

  return (
    (status === 409 || message.includes("HTTP 409")) &&
    message.includes("not active on this worker") &&
    message.includes("cannot be streamed")
  );
}

export function clearReconnectRun(
  threadId: string | null | undefined,
  runId: string,
): void {
  if (typeof window === "undefined" || !threadId) return;

  const key = `lg:stream:${threadId}`;
  try {
    const storage = window.sessionStorage;
    if (storage.getItem(key) === runId) {
      storage.removeItem(key);
    }
  } catch {
    // Ignore storage access failures so reconnect cleanup never throws.
  }
}

/**
 * Create the standard MaiaClient that talks to the gateway via the
 * backend base URL.
 */
function createCompatibleClient(isMock?: boolean): MaiaClient {
  const baseUrl = isMock ? getMockBaseURL() : getBackendBaseURL();
  return new MaiaClient({ baseUrl });
}

const _clients = new Map<string, MaiaClient>();
export function getAPIClient(isMock?: boolean): MaiaClient {
  const cacheKey = isMock ? "mock" : "default";
  let client = _clients.get(cacheKey);

  if (!client) {
    client = createCompatibleClient(isMock);
    _clients.set(cacheKey, client);
  }

  return client;
}
