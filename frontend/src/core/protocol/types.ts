/**
 * Maia protocol types — frontend-owned interfaces that decouple the UI from
 * the underlying transport.
 *
 * All components and business logic should import from this module.
 * The transport layer (`client.ts` + `stream.ts`) implements the API
 * contract defined here.
 */

// ---------------------------------------------------------------------------
// Message types
// ---------------------------------------------------------------------------

/** A single text or image block inside a message's content. */
export type ContentBlock =
  | { type: "text"; text: string }
  | { type: "image_url"; image_url: string | { url: string; detail?: "auto" | "low" | "high" } };

/** Message content — either a plain string or an array of content blocks. */
export type MessageContent = string | ContentBlock[];

/** A tool call from an AI message. */
export interface ToolCall {
  name: string;
  args: Record<string, any>; // eslint-disable-line @typescript-eslint/no-explicit-any -- tool args are dynamic by nature
  id?: string;
  type?: "tool_call";
}

/** Usage metadata for AI messages. */
export interface UsageMetadata {
  input_tokens: number;
  output_tokens: number;
  total_tokens: number;
  input_token_details?: {
    audio?: number;
    cache_read?: number;
    cache_creation?: number;
  };
  output_token_details?: {
    audio?: number;
    reasoning?: number;
  };
}

/** Base fields shared by all message types. */
export interface BaseMessage {
  id?: string;
  content: MessageContent;
  name?: string;
  additional_kwargs?: Record<string, unknown>;
  response_metadata?: Record<string, unknown>;
}

/** A human (user) message. */
export interface HumanMessage extends BaseMessage {
  type: "human";
  example?: boolean;
}

/** An AI (assistant) message, possibly with tool calls. */
export interface AIMessage extends BaseMessage {
  type: "ai";
  tool_calls?: ToolCall[];
  usage_metadata?: UsageMetadata;
}

/** A tool result message. */
export interface ToolMessage extends BaseMessage {
  type: "tool";
  tool_call_id: string;
  status?: "error" | "success";
  artifact?: unknown;
}

/** A system message. */
export interface SystemMessage extends BaseMessage {
  type: "system";
}

/** A remove-message directive. */
export interface RemoveMessage extends BaseMessage {
  type: "remove";
}

/** A function message (legacy). */
export interface FunctionMessage extends BaseMessage {
  type: "function";
}

/** Union of all message types — this is the primary message type used everywhere. */
export type MaiaMessage =
  | HumanMessage
  | AIMessage
  | ToolMessage
  | SystemMessage
  | FunctionMessage
  | RemoveMessage;

// ---------------------------------------------------------------------------
// Thread types
// ---------------------------------------------------------------------------

export type ThreadStatus = "idle" | "busy" | "interrupted" | "error";

/** A conversation thread. */
export interface MaiaThread<ValuesType = Record<string, unknown>> {
  thread_id: string;
  created_at: string;
  updated_at: string;
  metadata: Record<string, unknown>;
  status: ThreadStatus;
  values: ValuesType;
  interrupts: Record<string, unknown[]>;
  config?: {
    tags?: string[];
    recursion_limit?: number;
    configurable?: Record<string, unknown>;
  };
  error?: string | Record<string, unknown>;
}

/** A run on a thread. */
export interface MaiaRun {
  run_id: string;
  thread_id: string;
  assistant_id?: string;
  created_at?: string;
  updated_at?: string;
  status: string;
  metadata?: Record<string, unknown> | null;
  multitask_strategy?: string | null;
}

// ---------------------------------------------------------------------------
// Thread state / checkpoint types
// ---------------------------------------------------------------------------

/** A checkpoint identifier within a thread's state history. */
export interface Checkpoint {
  thread_id: string;
  checkpoint_ns: string;
  checkpoint_id: string | null;
  checkpoint_map: Record<string, unknown> | null;
}

/** A task within a thread state step. */
export interface ThreadTask {
  id: string;
  name: string;
  error?: unknown;
  interrupts?: unknown[];
  state?: unknown;
}

/**
 * A snapshot of a thread's state at a given checkpoint.
 *
 * The gateway API returns this shape from `threads.getState`
 * and `threads.getHistory`.
 */
export interface MaiaThreadState<ValuesType = Record<string, unknown>> {
  values: ValuesType;
  next: string[];
  checkpoint: Checkpoint;
  metadata: Record<string, unknown> | null;
  created_at: string | null;
  parent_checkpoint: Checkpoint | null;
  tasks: ThreadTask[];
}

// ---------------------------------------------------------------------------
// Thread search parameters
// ---------------------------------------------------------------------------

/** Parameters accepted by the thread search endpoint. */
export interface ThreadSearchParams {
  limit?: number;
  offset?: number;
  sortBy?: "created_at" | "updated_at" | "thread_id" | "status";
  sortOrder?: "asc" | "desc";
  select?: string[];
  metadata?: Record<string, unknown> | null;
  status?: ThreadStatus;
  ids?: string[];
  values?: Record<string, unknown>;
}

// ---------------------------------------------------------------------------
// Stream types
// ---------------------------------------------------------------------------

/** Stream event types emitted by the gateway. */
export type StreamEventType =
  | "metadata"
  | "messages/partial"
  | "messages/complete"
  | "values"
  | "updates"
  | "error"
  | "end";

/** Metadata event — the first event in every stream. */
export interface StreamMetadata {
  run_id: string;
  thread_id: string;
}

/** Base stream interface for the useMaiaStream hook. */
export interface StreamState<T = Record<string, unknown>> {
  messages: MaiaMessage[];
  values: T;
  isLoading: boolean;
  error: Error | undefined;
}

/**
 * A tool call paired with its result message.
 * Mirrors the SDK's ToolCallWithResult for component compatibility.
 */
export interface ToolCallWithResult {
  call: ToolCall;
  result?: MaiaMessage;
}

/**
 * Message metadata returned by getMessagesMetadata.
 * Stub — full branch metadata is not yet supported by the gateway.
 */
export interface MessageMetadata {
  messageId: string;
  firstSeenState: MaiaThreadState | undefined;
  branch: string | undefined;
  branchOptions: string[] | undefined;
  streamMetadata: Record<string, unknown> | undefined;
}

/**
 * Base stream interface consumed by components (message-list, thread-title, etc.).
 *
 * Previously re-exported from the SDK; now Maia-owned.
 */
export interface BaseStream<
  StateType extends Record<string, unknown> = Record<string, unknown>,
> {
  /** Current state values. */
  values: StateType;
  /** Last error from the stream. */
  error: unknown;
  /** Whether the stream is currently running. */
  isLoading: boolean;
  /** Whether the thread state is loading (initial fetch). */
  isThreadLoading: boolean;
  /** Accumulated messages. */
  messages: MaiaMessage[];
  /** Tool calls paired with their results. */
  toolCalls: ToolCallWithResult[];
  /** Get tool calls for a specific AI message. */
  getToolCalls: (message: AIMessage) => ToolCallWithResult[];
  /** Interrupt value (undefined when not interrupted). */
  interrupt: unknown;
  /** All currently active and completed subagent streams. */
  subagents: Map<string, never>;
  /** Currently active subagents. */
  activeSubagents: never[];
  /** Get subagent by tool call ID. */
  getSubagent: (toolCallId: string) => undefined;
  /** Get all subagents of a specific type. */
  getSubagentsByType: (type: string) => never[];
  /** Get all subagents triggered by a specific AI message. */
  getSubagentsByMessage: (messageId: string) => never[];
  /** Submit a new run to the stream. */
  submit: (
    values: Partial<StateType> | null | undefined,
    options?: Record<string, unknown>,
  ) => Promise<void>;
  /** Stop the current stream. */
  stop: () => Promise<void>;
  /** Get message metadata (branch info, etc.). */
  getMessagesMetadata: (
    message: MaiaMessage,
    index?: number,
  ) => MessageMetadata | undefined;
  /** Current branch. */
  branch: string;
  /** Set the current branch. */
  setBranch: (branch: string) => void;
  /** Thread state history. */
  history: MaiaThreadState<StateType>[];
  /** Join an active stream. */
  joinStream: (runId: string, lastEventId?: string) => Promise<void>;
  /** The MaiaClient instance. */
  client: unknown;
  /** The assistant ID. */
  assistantId: string;
}
