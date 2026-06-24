/**
 * Protocol adapter — re-exports from the protocol layer under legacy names
 * used throughout the codebase.
 *
 * Components import from `@/core/protocol` and get these re-exports
 * transparently — no component changes are needed.
 */

export { useMaiaStream as useStream } from "./stream";
export type {
  MaiaStreamSubmitOptions,
  MaiaStream as MaiaStreamType,
  RunCallbackMeta,
  UseMaiaStreamOptions,
} from "./stream";
