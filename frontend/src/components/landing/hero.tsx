"use client";

import { ChevronRightIcon } from "lucide-react";
import Link from "next/link";

import { Button } from "@/components/ui/button";
import {
  AnimatedSpan,
  Terminal,
  TypingAnimation,
} from "@/components/ui/terminal";

export function Hero({ className: _className }: { className?: string }) {
  return (
    <div className="flex min-h-screen w-full flex-col items-center justify-center">
      {/* Subtle grid background */}
      <div
        className="pointer-events-none absolute inset-0 z-0 opacity-[0.03]"
        style={{
          backgroundImage:
            "linear-gradient(rgba(255,255,255,0.1) 1px, transparent 1px), linear-gradient(90deg, rgba(255,255,255,0.1) 1px, transparent 1px)",
          backgroundSize: "40px 40px",
        }}
      />

      {/* Content */}
      <div className="container-md relative z-10 mx-auto flex max-w-5xl flex-col items-center gap-12 px-6 pt-24 lg:flex-row lg:gap-16 lg:pt-0">
        {/* Left: Heading + copy */}
        <div className="flex flex-1 flex-col items-center gap-6 text-center lg:items-start lg:text-left">
          <h1 className="text-4xl font-bold leading-tight tracking-tight md:text-6xl">
            Your agent,{" "}
            <span className="bg-gradient-to-r from-[#00d4aa] to-[#00b4d8] bg-clip-text text-transparent">
              not your chatbot.
            </span>
          </h1>
          <p className="text-muted-foreground max-w-lg text-lg leading-relaxed md:text-xl">
            Maia runs a ReAct loop with tools, subagents, memory, and 24
            middleware layers. Single Go binary. No Python needed.
          </p>

          {/* Install one-liner */}
          <div className="bg-border/50 flex w-full max-w-md items-center gap-3 rounded-lg border px-4 py-3 font-mono text-sm">
            <span className="text-[#00d4aa] select-none">$</span>
            <span className="text-foreground/80 truncate">go install github.com/alaninnovates/maia/cmd/maia@latest</span>
          </div>

          <div className="flex items-center gap-4">
            <Link href="/workspace">
              <Button size="lg" className="gap-2">
                <span>Get Started</span>
                <ChevronRightIcon className="size-4" />
              </Button>
            </Link>
            <a
              href="https://github.com/alaninnovates/maia"
              target="_blank"
              rel="noopener noreferrer"
            >
              <Button variant="outline" size="lg">
                View on GitHub
              </Button>
            </a>
          </div>
        </div>

        {/* Right: Terminal demo */}
        <div className="w-full flex-1 max-w-xl">
          <Terminal className="h-[380px] w-full" startOnView={false}>
            <TypingAnimation duration={40}>
              $ maia &quot;fix the top 3 issues&quot;
            </TypingAnimation>
            <AnimatedSpan delay={1200} className="text-[#00d4aa]">
              ▶ Analyzing repository structure...
            </AnimatedSpan>
            <AnimatedSpan delay={2000} className="text-zinc-400">
              ▶ tool: shell → gh issue list --limit 10
            </AnimatedSpan>
            <AnimatedSpan delay={2800} className="text-zinc-400">
              ▶ tool: read_file → src/auth/middleware.go
            </AnimatedSpan>
            <AnimatedSpan delay={3600} className="text-blue-400">
              ▶ tool: delegate_task → &quot;Fix the race condition&quot;
            </AnimatedSpan>
            <AnimatedSpan delay={4200} className="text-blue-400/70">
              &nbsp;&nbsp;└─ sub-agent: 3 tool calls... Done ✓
            </AnimatedSpan>
            <AnimatedSpan delay={5000} className="text-zinc-400">
              ▶ tool: shell → git diff --stat
            </AnimatedSpan>
            <AnimatedSpan delay={5800} className="text-[#00d4aa]">
              ▶ safety_finish: ✓ no harmful output
            </AnimatedSpan>
            <AnimatedSpan delay={6400} className="text-[#00d4aa]">
              ▶ loop_detection: ✓ no infinite loop
            </AnimatedSpan>
            <AnimatedSpan delay={7200} className="text-[#00d4aa]">
              ✓ 3 issues resolved. PR #205 created.
            </AnimatedSpan>
          </Terminal>
        </div>
      </div>
    </div>
  );
}
