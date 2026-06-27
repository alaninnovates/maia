"use client";

import MagicBento, { type BentoCardProps } from "@/components/ui/magic-bento";
import { cn } from "@/lib/utils";

import { Section } from "../section";

const COLOR = "#0a0a0a";
const features: BentoCardProps[] = [
  {
    color: COLOR,
    label: "Agent Core",
    title: "ReAct Loop + 24 Middleware",
    description:
      "Safety, memory, loop detection, guardrails, token budgets — all composable",
  },
  {
    color: COLOR,
    label: "Concurrency",
    title: "Parallel Tool Execution",
    description:
      "Multiple tool calls run concurrently — delegate 3 research tasks, get results in parallel",
  },
  {
    color: COLOR,
    label: "Extensible",
    title: "Skills + MCP Tools",
    description:
      "Plug, play, or swap tools. Add skills with a markdown file. Connect MCP servers.",
  },
  {
    color: COLOR,
    label: "Multi-Channel",
    title: "Web, Slack, Feishu, Telegram",
    description:
      "Same agent, multiple surfaces. Edit-in-place for instant responses",
  },
  {
    color: COLOR,
    label: "Single Binary",
    title: "17 MB, No Python Needed",
    description:
      "Pure Go with no CGO. Static binary. SQLite built-in. One command to start.",
  },
  {
    color: COLOR,
    label: "Integrations",
    title: "Claude Code + ACP Agents",
    description:
      "Invoke Claude Code or any ACP-compatible agent as a tool",
  },
];

export function WhatsNewSection({ className }: { className?: string }) {
  return (
    <Section
      className={cn("", className)}
      title="Built for Real Work"
      subtitle="Not a chat wrapper — a full agent system with safety, memory, and extensibility"
    >
      <div className="flex w-full items-center justify-center">
        <MagicBento data={features} />
      </div>
    </Section>
  );
}
