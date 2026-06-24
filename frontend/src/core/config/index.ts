import { env } from "@/env";

function getBaseOrigin() {
  if (typeof window !== "undefined") {
    return window.location.origin;
  }
  // Fallback for SSR
  return "http://localhost:3000";
}

export function getBackendBaseURL() {
  if (env.NEXT_PUBLIC_BACKEND_BASE_URL) {
    return new URL(env.NEXT_PUBLIC_BACKEND_BASE_URL, getBaseOrigin())
      .toString()
      .replace(/\/+$/, "");
  } else {
    return "";
  }
}

/**
 * Returns the base URL for mock API routes.
 * Used by the mock MaiaClient to route to Next.js /mock/api/* handlers.
 */
export function getMockBaseURL() {
  if (typeof window !== "undefined") {
    return `${window.location.origin}/mock/api`;
  }
  return "http://localhost:3000/mock/api";
}
