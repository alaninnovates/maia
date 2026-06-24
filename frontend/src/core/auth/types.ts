import { z } from "zod";

// ── User schema (single source of truth) ──────────────────────────

// The gateway's /api/v1/auth/me endpoint returns:
//   { id, name, email, avatar, is_admin }
// We accept that shape and transform it into the frontend's User type.

const gatewayUserSchema = z.object({
  id: z.string(),
  name: z.string().optional().default(""),
  email: z.string().optional().default(""),
  avatar: z.string().optional().default(""),
  is_admin: z.boolean().optional().default(false),
  // Fields that may be present when auth is enabled
  needs_setup: z.boolean().optional().default(false),
  oauth_provider: z.string().nullable().optional().default(null),
});

export const userSchema = gatewayUserSchema.transform((data) => ({
  id: data.id,
  email: data.email || "user@example.local",
  system_role: data.is_admin ? "admin" as const : "user" as const,
  name: data.name,
  avatar: data.avatar,
  needs_setup: data.needs_setup,
  oauth_provider: data.oauth_provider ?? null,
}));

export type User = Omit<z.infer<typeof userSchema>, "oauth_provider"> & {
  oauth_provider?: string | null;
  name?: string;
  avatar?: string;
};

// ── SSR auth result (tagged union) ────────────────────────────────

export type AuthResult =
  | { tag: "authenticated"; user: User }
  | { tag: "needs_setup"; user: User }
  | { tag: "system_setup_required" }
  | { tag: "unauthenticated" }
  | { tag: "gateway_unavailable" }
  | { tag: "config_error"; message: string };

export function assertNever(x: never): never {
  throw new Error(`Unexpected auth result: ${JSON.stringify(x)}`);
}

export function buildLoginUrl(returnPath: string): string {
  return `/login?next=${encodeURIComponent(returnPath)}`;
}

// ── Backend error response parsing ────────────────────────────────

const AUTH_ERROR_CODES = [
  "invalid_credentials",
  "token_expired",
  "token_invalid",
  "user_not_found",
  "email_already_exists",
  "provider_not_found",
  "not_authenticated",
  "system_already_initialized",
] as const;

export type AuthErrorCode = (typeof AUTH_ERROR_CODES)[number];

export interface AuthErrorResponse {
  code: AuthErrorCode;
  message: string;
}

const AuthErrorSchema = z.object({
  code: z.enum(AUTH_ERROR_CODES),
  message: z.string(),
});

const ErrorDetailSchema = z.object({
  msg: z.string(),
  type: z.enum(["value_error"]),
  loc: z.array(z.string()),
});

export function parseAuthError(data: unknown): AuthErrorResponse {
  // Try top-level {code, message} first
  const parsed = AuthErrorSchema.safeParse(data);
  if (parsed.success) return parsed.data;

  // Handle gateway's {error, message} format (maps "error" → "code")
  if (
    typeof data === "object" &&
    data !== null &&
    "error" in data &&
    "message" in data
  ) {
    const errObj = data as { error: string; message: string };
    return {
      code: AUTH_ERROR_CODES.includes(errObj.error as AuthErrorCode)
        ? (errObj.error as AuthErrorCode)
        : "invalid_credentials",
      message: errObj.message,
    };
  }

  // Unwrap FastAPI's {detail: {code, message}} envelope
  if (typeof data === "object" && data !== null && "detail" in data) {
    const detail = (data as Record<string, unknown>).detail;
    const nested = AuthErrorSchema.safeParse(detail);
    if (nested.success) return nested.data;
    // Legacy string-detail responses
    if (typeof detail === "string") {
      return { code: "invalid_credentials", message: detail };
    } else if (Array.isArray(detail)) {
      // Handle list of error details (e.g. from Pydantic validation)
      const firstDetail = detail[0];
      if (typeof firstDetail === "object" && firstDetail !== null) {
        const errorDetail = ErrorDetailSchema.safeParse(firstDetail);
        if (errorDetail.success) {
          return { code: "invalid_credentials", message: errorDetail.data.msg };
        }
      }
    } else if (typeof detail === "object" && detail !== null) {
      const errorDetail = ErrorDetailSchema.safeParse(detail);
      if (errorDetail.success) {
        return { code: "invalid_credentials", message: errorDetail.data.msg };
      }
    }
  }

  return { code: "invalid_credentials", message: "Authentication failed" };
}
