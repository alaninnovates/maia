"use client";

import {
  AnimatedSpan,
  Terminal,
  TypingAnimation,
} from "@/components/ui/terminal";

import { Section } from "../section";

export function SandboxSection({ className }: { className?: string }) {
  return (
    <Section
      className={className}
      title="Sandboxed Execution"
      subtitle="Your agent gets a real computer — shell, filesystem, and long-running tasks"
    >
      <div className="mt-8 flex w-full max-w-6xl flex-col items-center gap-12 lg:flex-row lg:gap-16">
        {/* Left: Terminal */}
        <div className="w-full flex-1">
          <Terminal className="h-[360px] w-full">
            <TypingAnimation duration={40}>
              $ maia &quot;analyze the sales data&quot;
            </TypingAnimation>
            <AnimatedSpan delay={800} className="text-[#00d4aa]">
              ▶ tool: shell → curl -O sales-2024.csv
            </AnimatedSpan>
            <AnimatedSpan delay={1600} className="text-zinc-400">
              &nbsp;&nbsp;Downloaded 12.4 MB
            </AnimatedSpan>
            <AnimatedSpan delay={2400} className="text-[#00d4aa]">
              ▶ tool: shell → python3 analyze.py
            </AnimatedSpan>
            <AnimatedSpan delay={3200} className="text-zinc-400">
              &nbsp;&nbsp;Processing 48,291 rows...
            </AnimatedSpan>
            <AnimatedSpan delay={4000} className="text-zinc-400">
              &nbsp;&nbsp;Generated 5 charts → /output/
            </AnimatedSpan>
            <AnimatedSpan delay={4800} className="text-[#00d4aa]">
              ▶ tool: write_file → report.md
            </AnimatedSpan>
            <AnimatedSpan delay={5600} className="text-[#00d4aa]">
              ✓ Analysis complete. Report saved.
            </AnimatedSpan>
          </Terminal>
        </div>

        {/* Right: Description */}
        <div className="w-full flex-1 space-y-6">
          <div className="space-y-4">
            <p className="text-sm font-medium tracking-wider text-[#00d4aa] uppercase">
              Execution
            </p>
            <h2 className="text-3xl font-bold tracking-tight md:text-4xl">
              Shell, files, and long-running tasks
            </h2>
          </div>

          <div className="space-y-4 text-lg text-zinc-400">
            <p>
              Maia executes shell commands, reads and writes files, and runs
              long tasks in a sandboxed environment. Use Docker for isolation, or
              enable <strong className="text-white">host bash mode</strong> for
              tools that need SSO and network access.
            </p>
          </div>

          {/* Feature Tags */}
          <div className="flex flex-wrap gap-3 pt-4">
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              Docker Sandbox
            </span>
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              Host Bash
            </span>
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              File I/O
            </span>
            <span className="border-border rounded-full border bg-zinc-900 px-4 py-2 text-sm text-zinc-300">
              Long-running
            </span>
          </div>
        </div>
      </div>
    </Section>
  );
}
