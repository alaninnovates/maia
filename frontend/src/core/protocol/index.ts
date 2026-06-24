/**
 * Maia protocol layer — the single import point for all message, thread, and
 * stream types.  Components import from `@/core/protocol` instead of the
 * individual protocol modules directly.
 */

// ---------------------------------------------------------------------------
// Maia-owned types (from types.ts) — the primary types used everywhere.
// The "Maia" prefix is dropped for ergonomic imports: consumers write
// `import type { Message } from "@/core/protocol"` and get the Maia type.
// The full names (MaiaMessage, MaiaRun, etc.) are available for cases
// where disambiguation is needed.
// ---------------------------------------------------------------------------

export type {
  // Message types
  AIMessage,
  BaseMessage,
  ContentBlock,
  FunctionMessage,
  HumanMessage,
  MessageContent,
  RemoveMessage,
  SystemMessage,
  ToolMessage,

  // Union type
  MaiaMessage as Message,

  // Tool / usage
  ToolCall,
  UsageMetadata,

  // Thread / run / state
  MaiaThread as Thread,
  MaiaRun as Run,
  MaiaThreadState as ThreadState,
  Checkpoint,
  ThreadTask,
  ThreadStatus,
  ThreadSearchParams,

  // Stream
  StreamEventType,
  StreamMetadata,
  StreamState,
  BaseStream,
  ToolCallWithResult,
  MessageMetadata,
} from "./types";

// Full "Maia" names available for disambiguation
export type {
  MaiaMessage,
  MaiaThread,
  MaiaRun,
  MaiaThreadState,
  ToolCall as MaiaToolCall,
} from "./types";

// ---------------------------------------------------------------------------
// Client and stream — Maia-owned implementations
// ---------------------------------------------------------------------------

export { MaiaClient, MaiaThreadsClient, MaiaRunsClient } from "./client";
export type { MaiaClientConfig, SSEEvent } from "./client";

// Legacy aliases for backward compatibility with existing imports.
export { useStream } from "./adapter";

export type { MaiaStreamSubmitOptions, RunCallbackMeta, UseMaiaStreamOptions } from "./stream";
