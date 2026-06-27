"use client";

import { GitHubLogoIcon } from "@radix-ui/react-icons";
import Link from "next/link";

import { AuroraText } from "@/components/ui/aurora-text";
import { Button } from "@/components/ui/button";

import { Section } from "../section";

export function CommunitySection() {
  return (
    <Section
      title={
        <AuroraText colors={["#00d4aa", "#00b4d8", "#00d4aa"]}>
          Join the Community
        </AuroraText>
      }
      subtitle="Contribute to Maia — an open-source agent system built in Go. MIT licensed."
    >
      <div className="flex justify-center">
        <Button className="text-xl" size="lg" asChild>
          <Link
            href="https://github.com/alaninnovates/maia"
            target="_blank"
            rel="noopener noreferrer"
          >
            <GitHubLogoIcon />
            Contribute on GitHub
          </Link>
        </Button>
      </div>
    </Section>
  );
}
