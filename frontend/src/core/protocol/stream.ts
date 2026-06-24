/**
 * useMaiaStream — a React hook for streaming Maia Gateway runs.
 *
 * Parses the gateway's SSE protocol directly and exposes a BaseStream-compatible
 * interface that existing components consume without modification.
 *
 * SSE event sequence from the gateway:
 *   metadata → messages/partial (×N) → messages/complete → values → updates → end
 *   (error may appear at any point before end)
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { isInactiveRunStreamError } from "@/core/api/api-client";

import type { MaiaClient, SSEEvent } from "./client";
import type {
  AIMessage,
  Checkpoint,
  MaiaMessage,
  MaiaThreadState,
  StreamMetadata,
  ToolCall,
} from "./types";

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

/** Callback when a new thread/run is created. */
export interface RunCallbackMeta {
  run_id: string;
  thread_id: string;
}

/** Submit options for the stream's submit() function. */
export interface MaiaStreamSubmitOptions {
  /** Thread ID for the run. */
  threadId?: string;
  /** Assistant ID to use. */
  assistantId?: string;
  /** Checkpoint to resume from. */
  checkpoint?: Omit<Checkpoint, "thread_id"> | null;
  /** Metadata for the run. */
  metadata?: Record<string, unknown>;
  /** Run config. */
  config?: {
    recursion_limit?: number;
    configurable?: Record<string, unknown>;
    [key: string]: unknown;
  };
  /** Context data passed to the agent. */
  context?: Record<string, unknown>;
  /** Whether to stream subgraphs. */
  streamSubgraphs?: boolean;
  /** Whether the stream is resumable. */
  streamResumable?: boolean;
  /** Stream modes. */
  streamMode?: string[];
  /** Abort signal. */
  signal?: AbortSignal;
}

/** Options for the useMaiaStream hook. */
export interface UseMaiaStreamOptions<
  StateType extends Record<string, unknown> = Record<string, unknown>,
> {
  /** The MaiaClient instance. */
  client: MaiaClient;
  /** The assistant ID to use for runs. */
  assistantId: string;
  /** The thread ID to stream from. Null/undefined for a new thread. */
  threadId?: string | null;
  /** Whether to reconnect an active run on mount. */
  reconnectOnMount?: boolean;
  /** How many state history entries to fetch. */
  fetchStateHistory?: boolean | { limit: number };
  /** Key within state that contains messages (default: "messages"). */
  messagesKey?: string;
  /** Callback when a new thread/run is created. */
  onCreated?: (meta: RunCallbackMeta) => void;
  /** Callback for agent events (on_tool_end, etc.). */
  onAgentEvent?: (event: { event: string; name: string; data: unknown }) => void;
  /** Callback for update events (partial state changes). */
  onUpdateEvent?: (data: Record<string, unknown>) => void;
  /** Callback for custom events (task_running, llm_retry, etc.). */
  onCustomEvent?: (data: unknown) => void;
  /** Callback when an error occurs. */
  onError?: (error: unknown) => void;
  /** Callback when the stream finishes. */
  onFinish?: (state: MaiaThreadState<StateType>) => void;
  /** Initial values to display while loading. */
  initialValues?: StateType | null;
}

/**
 * The stream interface exposed by useMaiaStream.
 *
 * This mirrors the SDK's BaseStream + UseStream types that components
 * already consume, so no component changes are needed.
 */
export interface MaiaStream<
  StateType extends Record<string, unknown> = Record<string, unknown>,
> {
  /** Current state values. */
  values: StateType;
  /** Accumulated messages. */
  messages: MaiaMessage[];
  /** Whether the stream is currently running. */
  isLoading: boolean;
  /** Whether the thread state is loading (initial fetch). */
  isThreadLoading: boolean;
  /** Last error from the stream. */
  error: unknown;
  /** Tool calls with results. */
  toolCalls: ToolCallWithResult[];
  /** Submit a new run to the stream. */
  submit: (
    values: Partial<StateType> | null | undefined,
    options?: MaiaStreamSubmitOptions,
  ) => Promise<void>;
  /** Stop the current stream. */
  stop: () => Promise<void>;
  /** Get message metadata (stub — returns undefined). */
  getMessagesMetadata: (
    message: MaiaMessage,
    index?: number,
  ) => MessageMetadata | undefined;
  /** Thread state history. */
  history: MaiaThreadState<StateType>[];
  /** Current branch. */
  branch: string;
  /** Set the current branch. */
  setBranch: (branch: string) => void;
  /** The client instance. */
  client: MaiaClient;
  /** The assistant ID. */
  assistantId: string;
  /** Join an active stream. */
  joinStream: (runId: string, lastEventId?: string) => Promise<void>;
  /** Interrupt value. */
  interrupt: undefined;
  /** Subagents map (stub — empty for now). */
  subagents: Map<string, never>;
  /** Active subagents (stub — empty for now). */
  activeSubagents: never[];
  /** Get tool calls for a specific AI message. */
  getToolCalls: (message: AIMessage) => ToolCallWithResult[];
  /** Get subagent by tool call ID (stub). */
  getSubagent: (toolCallId: string) => undefined;
  /** Get subagents by type (stub). */
  getSubagentsByType: (type: string) => never[];
  /** Get subagents by message ID (stub). */
  getSubagentsByMessage: (messageId: string) => never[];
}

/** Tool call paired with its result message. */
export interface ToolCallWithResult {
  call: ToolCall;
  result?: MaiaMessage;
}

/** Message metadata (stub — minimal interface). */
export interface MessageMetadata {
  messageId: string;
  firstSeenState: MaiaThreadState | undefined;
  branch: string | undefined;
  branchOptions: string[] | undefined;
  streamMetadata: Record<string, unknown> | undefined;
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

const EMPTY_VALUES: Record<string, unknown> = {};

/** Merge a partial message update into an existing message. */
function mergeMessage(
  existing: MaiaMessage,
  partial: Record<string, unknown>,
): MaiaMessage {
  return { ...existing, ...partial } as MaiaMessage;
}

/** Check if a message is an AI message. */
function isAIMessage(msg: MaiaMessage): msg is AIMessage {
  return msg.type === "ai";
}

/**
 * Find or create a message in the list by ID, applying the update.
 * Returns a new array (immutable).
 */
function upsertMessage(
  messages: MaiaMessage[],
  raw: Record<string, unknown>,
): MaiaMessage[] {
  const msg = raw as unknown as MaiaMessage;
  const id = msg.id;

  if (!id) {
    return [...messages, msg];
  }

  const idx = messages.findIndex((m) => m.id === id);
  if (idx === -1) {
    return [...messages, msg];
  }

  const updated = mergeMessage(messages[idx]!, raw);
  const next = [...messages];
  next[idx] = updated;
  return next;
}

/**
 * Replace a message by ID, or append if not found.
 * Used for "complete" events that should replace partial messages.
 */
function replaceOrAppendMessage(
  messages: MaiaMessage[],
  raw: Record<string, unknown>,
): MaiaMessage[] {
  const msg = raw as unknown as MaiaMessage;
  const id = msg.id;

  if (!id) {
    return [...messages, msg];
  }

  const idx = messages.findIndex((m) => m.id === id);
  if (idx === -1) {
    return [...messages, msg];
  }

  const next = [...messages];
  next[idx] = msg;
  return next;
}

// ---------------------------------------------------------------------------
// Hook
// ---------------------------------------------------------------------------

export function useMaiaStream<
  StateType extends Record<string, unknown> = Record<string, unknown>,
>(options: UseMaiaStreamOptions<StateType>): MaiaStream<StateType> {
  const {
    client,
    assistantId,
    threadId,
    reconnectOnMount,
    fetchStateHistory,
    messagesKey = "messages",
    onCreated,
    onAgentEvent,
    onUpdateEvent,
    onCustomEvent,
    onError,
    onFinish,
    initialValues,
  } = options;

  // ---- State ----
  const [values, setValues] = useState<StateType>(
    () => (initialValues ?? EMPTY_VALUES) as StateType,
  );
  const [messages, setMessages] = useState<MaiaMessage[]>([]);
  const [isLoading, setIsLoading] = useState(false);
  const [isThreadLoading, setIsThreadLoading] = useState(true);
  const [error, setError] = useState<unknown>(undefined);
  const [history, setHistory] = useState<MaiaThreadState<StateType>[]>([]);
  const [branch, setBranch] = useState("");

  // ---- Refs for all option values ----
  // Using refs avoids unstable callback identities caused by new object
  // references on every render (e.g. fetchStateHistory: { limit: 1 }).
  // This is the same pattern the SDK's useStream uses internally.
  const abortRef = useRef<AbortController | null>(null);
  const currentRunIdRef = useRef<string | null>(null);
  const valuesRef = useRef<StateType>(values);
  const clientRef = useRef(client);
  const assistantIdRef = useRef(assistantId);
  const threadIdRef = useRef(threadId);
  const fetchStateHistoryRef = useRef(fetchStateHistory);
  const messagesKeyRef = useRef(messagesKey);
  const initialValuesRef = useRef(initialValues);
  const reconnectOnMountRef = useRef(reconnectOnMount);
  const isLoadingRef = useRef(false);

  // Callback refs — always up to date without causing re-subscriptions.
  const onCreatedRef = useRef(onCreated);
  const onAgentEventRef = useRef(onAgentEvent);
  const onUpdateEventRef = useRef(onUpdateEvent);
  const onCustomEventRef = useRef(onCustomEvent);
  const onErrorRef = useRef(onError);
  const onFinishRef = useRef(onFinish);

  // ---- Keep refs in sync on every render ----
  valuesRef.current = values;
  clientRef.current = client;
  assistantIdRef.current = assistantId;
  threadIdRef.current = threadId;
  fetchStateHistoryRef.current = fetchStateHistory;
  messagesKeyRef.current = messagesKey;
  initialValuesRef.current = initialValues;
  reconnectOnMountRef.current = reconnectOnMount;
  onCreatedRef.current = onCreated;
  onAgentEventRef.current = onAgentEvent;
  onUpdateEventRef.current = onUpdateEvent;
  onCustomEventRef.current = onCustomEvent;
  onErrorRef.current = onError;
  onFinishRef.current = onFinish;

  // ---- Load thread state ----
  // No dependency array — uses refs for all captured values so it's stable.
  const loadThreadState = useCallback(
    async (tid: string) => {
      setIsThreadLoading(true);
      try {
        const state = await clientRef.current.threads.getState<StateType>(tid);
        setValues(state.values);
        const key = messagesKeyRef.current;
        const stateMessages =
          (state.values as Record<string, unknown>)?.[key];
        if (Array.isArray(stateMessages)) {
          setMessages(stateMessages as MaiaMessage[]);
        }

        // Load history if requested.
        const fsh = fetchStateHistoryRef.current;
        if (fsh) {
          const limit =
            typeof fsh === "object" && "limit" in fsh ? fsh.limit : 10;
          try {
            const hist = await clientRef.current.threads.getHistory<StateType>(tid, {
              limit,
            });
            setHistory(hist);
          } catch {
            // History is optional — don't fail on it.
          }
        }
      } catch (err) {
        // Thread might not exist yet (new thread).
        console.warn("[useMaiaStream] Failed to load thread state:", err);
      } finally {
        setIsThreadLoading(false);
      }
    },
    [], // stable — all values read from refs
  );

  // ---- Process SSE events ----
  // Stable callback — reads option values from refs.
  const processSSEEvent = useCallback(
    (sseEvent: SSEEvent) => {
      const { event, data } = sseEvent;

      // Try to parse the data as JSON.
      let parsed: unknown;
      try {
        parsed = data ? JSON.parse(data) : null;
      } catch {
        parsed = data || null;
      }

      switch (event) {
        case "metadata": {
          const meta = parsed as StreamMetadata | null;
          if (meta) {
            currentRunIdRef.current = meta.run_id;
            // Persist the run ID for reconnection on page reload.
            const tid = threadIdRef.current ?? meta.thread_id;
            try {
              sessionStorage.setItem(`lg:stream:${tid}`, meta.run_id);
            } catch {
              // Ignore storage errors.
            }
            onCreatedRef.current?.(meta);
          }
          break;
        }

        case "messages/partial": {
          if (parsed && typeof parsed === "object") {
            const raw = parsed as Record<string, unknown>;
            setMessages((prev) => upsertMessage(prev, raw));
          }
          break;
        }

        case "messages/complete": {
          if (parsed && typeof parsed === "object") {
            const raw = parsed as Record<string, unknown>;
            setMessages((prev) => replaceOrAppendMessage(prev, raw));
          }
          break;
        }

        case "values": {
          if (parsed && typeof parsed === "object") {
            const stateValues = parsed as Record<string, unknown>;
            setValues(stateValues as StateType);
            const key = messagesKeyRef.current;
            const stateMessages = stateValues[key];
            if (Array.isArray(stateMessages)) {
              setMessages(stateMessages as MaiaMessage[]);
            }
          }
          break;
        }

        case "updates": {
          if (parsed && typeof parsed === "object") {
            onUpdateEventRef.current?.(parsed as Record<string, unknown>);
          }
          break;
        }

        case "events": {
          // Agent events (on_tool_end, etc.)
          if (parsed && typeof parsed === "object") {
            const evt = parsed as Record<string, unknown>;
            onAgentEventRef.current?.({
              event: (evt.event as string) ?? "",
              name: (evt.name as string) ?? "",
              data: evt.data,
            });
          }
          break;
        }

        case "custom": {
          onCustomEventRef.current?.(parsed);
          break;
        }

        case "error": {
          const errObj = parsed as Record<string, unknown> | null;
          const errMsg =
            errObj && typeof errObj.message === "string"
              ? errObj.message
              : "Stream error";
          const err = new Error(errMsg);
          setError(err);
          onErrorRef.current?.(err);
          break;
        }

        case "end": {
          // Stream completed. Build a ThreadState for the onFinish callback.
          setIsLoading(false);
          isLoadingRef.current = false;

          // Clear the reconnect entry since the run is complete.
          const tid = threadIdRef.current;
          if (tid) {
            try {
              sessionStorage.removeItem(`lg:stream:${tid}`);
            } catch {
              // Ignore storage errors.
            }
          }

          // Build a synthetic ThreadState for the onFinish callback.
          const finishState: MaiaThreadState<StateType> = {
            values: valuesRef.current,
            next: [],
            checkpoint: {
              thread_id: tid ?? "",
              checkpoint_ns: "",
              checkpoint_id: null,
              checkpoint_map: null,
            },
            metadata: null,
            created_at: null,
            parent_checkpoint: null,
            tasks: [],
          };

          onFinishRef.current?.(finishState);
          break;
        }

        default:
          // Unknown event — ignore silently.
          break;
      }
    },
    [], // stable — reads option values from refs
  );

  // ---- Stream a run ----
  const streamRun = useCallback(
    async (
      tid: string,
      input: Partial<StateType> | null | undefined,
      submitOptions?: MaiaStreamSubmitOptions,
    ) => {
      // Cancel any in-flight stream.
      if (abortRef.current) {
        abortRef.current.abort();
      }
      const abortController = new AbortController();
      abortRef.current = abortController;

      setIsLoading(true);
      isLoadingRef.current = true;
      setError(undefined);

      const streamPayload: Record<string, unknown> = {
        assistant_id: submitOptions?.assistantId ?? assistantIdRef.current,
        input: input ?? null,
        stream_mode: submitOptions?.streamMode ?? [
          "values",
          "messages",
          "messages-tuple",
          "updates",
          "events",
          "custom",
        ],
        stream_subgraphs: submitOptions?.streamSubgraphs ?? true,
        stream_resumable: submitOptions?.streamResumable ?? true,
        config: {
          recursion_limit: 1000,
          ...submitOptions?.config,
        },
      };

      if (submitOptions?.context) {
        streamPayload.context = submitOptions.context;
      }
      if (submitOptions?.metadata) {
        streamPayload.metadata = submitOptions.metadata;
      }
      if (submitOptions?.checkpoint) {
        streamPayload.checkpoint = submitOptions.checkpoint;
      }

      try {
        for await (const sseEvent of clientRef.current.runs.stream(
          tid,
          assistantIdRef.current,
          streamPayload,
          abortController.signal,
        )) {
          if (abortController.signal.aborted) break;
          processSSEEvent(sseEvent);
        }
      } catch (err) {
        if (abortController.signal.aborted) {
          return;
        }
        setError(err);
        onErrorRef.current?.(err);
      } finally {
        if (abortRef.current === abortController) {
          abortRef.current = null;
        }
        setIsLoading(false);
        isLoadingRef.current = false;
      }
    },
    [processSSEEvent],
  );

  // ---- Submit ----
  const submit = useCallback(
    async (
      input: Partial<StateType> | null | undefined,
      submitOptions?: MaiaStreamSubmitOptions,
    ) => {
      let tid = threadIdRef.current ?? submitOptions?.threadId;

      // Ensure the thread exists on the server before streaming.
      // If no thread ID yet, create a new thread (auto-generated ID).
      // If a thread ID is provided (e.g. client-generated UUID for new chats,
      // or an existing thread ID), call create with that ID — the gateway
      // returns the existing thread if it already exists, or creates it.
      try {
        const thread = await clientRef.current.threads.create<StateType>({
          threadId: tid ?? undefined,
          metadata: submitOptions?.metadata,
        });
        tid = thread.thread_id;
        threadIdRef.current = tid;
      } catch (err) {
        setError(err);
        onErrorRef.current?.(err);
        return;
      }

      await streamRun(tid, input, submitOptions);
    },
    [streamRun],
  );

  // ---- Stop ----
  const stop = useCallback(async () => {
    if (abortRef.current) {
      abortRef.current.abort();
      abortRef.current = null;
    }
    setIsLoading(false);
    isLoadingRef.current = false;

    // Optionally cancel the run on the server.
    const tid = threadIdRef.current;
    const runId = currentRunIdRef.current;
    if (tid && runId) {
      try {
        await clientRef.current.runs.cancel(tid, runId);
      } catch {
        // Best-effort cancel — ignore errors.
      }
      // Clear the reconnect entry.
      try {
        sessionStorage.removeItem(`lg:stream:${tid}`);
      } catch {
        // Ignore storage errors.
      }
    }
  }, []);

  // ---- Join stream ----
  const joinStream = useCallback(
    async (runId: string, lastEventId?: string) => {
      const tid = threadIdRef.current;
      if (!tid) return;

      // Cancel any in-flight stream.
      if (abortRef.current) {
        abortRef.current.abort();
      }
      const abortController = new AbortController();
      abortRef.current = abortController;

      setIsLoading(true);
      isLoadingRef.current = true;
      setError(undefined);
      currentRunIdRef.current = runId;

      try {
        for await (const sseEvent of clientRef.current.runs.joinStream(tid, runId, {
          signal: abortController.signal,
          lastEventId,
        })) {
          if (abortController.signal.aborted) break;
          processSSEEvent(sseEvent);
        }
      } catch (err) {
        if (abortController.signal.aborted) {
          return;
        }
        // If the run is no longer active (completed before page reload),
        // silently clear the stale reconnect data instead of showing an error.
        if (isInactiveRunStreamError(err)) {
          try {
            sessionStorage.removeItem(`lg:stream:${tid}`);
          } catch {
            // Ignore storage errors.
          }
          return;
        }
        setError(err);
        onErrorRef.current?.(err);
      } finally {
        if (abortRef.current === abortController) {
          abortRef.current = null;
        }
        setIsLoading(false);
        isLoadingRef.current = false;
      }
    },
    [processSSEEvent],
  );

  // ---- Load thread on mount / threadId change ----
  // Only depends on `threadId` (a string) so it runs once per thread.
  // `loadThreadState` and `initialValues` are read from refs, not deps.
  useEffect(() => {
    const tid = threadId;
    threadIdRef.current = tid ?? null;

    if (tid) {
      void loadThreadState(tid);
    } else {
      // No thread ID — reset to initial state.
      setValues((initialValuesRef.current ?? EMPTY_VALUES) as StateType);
      setMessages([]);
      setHistory([]);
      setIsThreadLoading(false);
    }
  }, [threadId, loadThreadState]);

  // ---- Reconnect on mount ----
  // Only depends on `threadId` (a string). Other values read from refs.
  // NOTE: The current gateway does not support re-streaming completed or
  // active runs (always returns 409), so we skip the joinStream attempt and
  // simply clean up any stale session storage entry. This avoids a console
  // 409 error on every page load. When the gateway adds stream-resumption
  // support, this effect can be re-enabled.
  useEffect(() => {
    if (!reconnectOnMountRef.current) return;

    const tid = threadId;
    if (!tid) return;

    // Clear any stale reconnect entry — the gateway can't resume streams.
    try {
      sessionStorage.removeItem(`lg:stream:${tid}`);
    } catch {
      // Ignore storage errors.
    }
  }, [threadId]);

  // ---- Abort on unmount ----
  useEffect(() => {
    return () => {
      if (abortRef.current) {
        abortRef.current.abort();
      }
    };
  }, []);

  // ---- Tool calls computation (memoized) ----
  const toolCalls = useMemo<ToolCallWithResult[]>(() => {
    const result: ToolCallWithResult[] = [];
    for (const msg of messages) {
      if (isAIMessage(msg) && msg.tool_calls) {
        for (const call of msg.tool_calls) {
          const toolResult = messages.find(
            (m) =>
              m.type === "tool" &&
              "tool_call_id" in m &&
              m.tool_call_id === call.id,
          );
          result.push({ call, result: toolResult });
        }
      }
    }
    return result;
  }, [messages]);

  const getToolCalls = useCallback(
    (message: AIMessage): ToolCallWithResult[] => {
      if (!message.tool_calls) return [];
      return message.tool_calls.map((call) => {
        const toolResult = messages.find(
          (m) =>
            m.type === "tool" &&
            "tool_call_id" in m &&
            m.tool_call_id === call.id,
        );
        return { call, result: toolResult };
      });
    },
    [messages],
  );

  const getMessagesMetadata = useCallback(
    (_message: MaiaMessage, _index?: number): MessageMetadata | undefined => {
      return undefined;
    },
    [],
  );

  // Stable empty collections for stub properties.
  const emptySubagentsMap = useMemo(() => new Map<string, never>(), []);

  return {
    values,
    messages,
    isLoading,
    isThreadLoading,
    error,
    toolCalls,
    submit,
    stop,
    getMessagesMetadata,
    history,
    branch,
    setBranch,
    client,
    assistantId,
    joinStream,
    interrupt: undefined,
    subagents: emptySubagentsMap,
    activeSubagents: [],
    getToolCalls,
    getSubagent: () => undefined,
    getSubagentsByType: () => [],
    getSubagentsByMessage: () => [],
  };
}
