"use client";

import { Section } from "../section";

export function ArchitectureSection({ className }: { className?: string }) {
  return (
    <Section
      className={className}
      title="How It Works"
      subtitle="A real agent system — not a chat wrapper"
    >
      <div className="mt-8 flex w-full flex-col items-center gap-12 px-4 lg:flex-row lg:gap-16">
        {/* Left: ASCII architecture diagram */}
        <div className="w-full flex-1">
          <div className="border-border bg-background/25 overflow-hidden rounded-xl border">
            <div className="border-border flex flex-col gap-y-2 border-b p-4">
              <div className="flex flex-row gap-x-2">
                <div className="h-2 w-2 rounded-full bg-red-500" />
                <div className="h-2 w-2 rounded-full bg-yellow-500" />
                <div className="h-2 w-2 rounded-full bg-green-500" />
              </div>
            </div>
            <pre className="text-muted-foreground overflow-x-auto p-6 text-xs leading-relaxed md:text-sm">
{`User ──→ [ Web UI / Slack / Feishu / CLI ]
                │
           ┌────▼─────┐
           │  Gateway  │  :8002
           └────┬─────┘
                │
    ┌───────────▼────────────┐
    │    ReAct Agent Loop    │
    │                        │
    │  ┌──────────────────┐  │
    │  │  24 Middleware    │  │
    │  │  safety · memory │  │
    │  │  todo · guardrail│  │
    │  └──────────────────┘  │
    │                        │
    │  ┌─────┐ ┌──────┐     │
    │  │ LLM │ │Memory│     │
    │  └─────┘ └──────┘     │
    │  ┌─────┐ ┌──────┐     │
    │  │Skill│ │Sub-  │     │
    │  │  s  │ │agent │     │
    │  └─────┘ └──────┘     │
    └───────────┬────────────┘
                │
           ┌────▼─────┐
           │  SQLite   │
           │ (no CGO)  │
           └───────────┘`}
            </pre>
          </div>
        </div>

        {/* Right: Feature list */}
        <div className="w-full flex-1 space-y-6">
          <div className="space-y-4">
            <p className="text-sm font-medium tracking-wider text-[#00d4aa] uppercase">
              Architecture
            </p>
            <h2 className="text-3xl font-bold tracking-tight md:text-4xl">
              One binary. Full agent system.
            </h2>
          </div>

          <div className="space-y-4 text-lg text-zinc-400">
            <p>
              Maia runs a <strong className="text-white">ReAct loop</strong>:
              call the model, execute tools, feed results back, repeat. 24
              middleware layers handle safety, memory, loop detection, and more.
            </p>
            <p>
              Sub-agents run{" "}
              <strong className="text-white">concurrently</strong> — delegate
              three research tasks and they all run in parallel.
            </p>
          </div>

          <div className="flex flex-wrap gap-3 pt-4">
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              24 Middleware
            </span>
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              ReAct Loop
            </span>
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              Sub-agents
            </span>
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              Skills
            </span>
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              Memory
            </span>
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              MCP Tools
            </span>
          </div>
        </div>
      </div>
    </Section>
  );
}
