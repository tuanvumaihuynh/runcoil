import type { ReactNode } from "react";

import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { runStatusHints, runStatusLabels, runStatusTones } from "@/features/runs/status";
import type { RunStatus, StatusTone } from "@/features/runs/status";
import { cn } from "@/lib/utils";

const dotClasses: Record<StatusTone, string> = {
  success: "bg-status-success",
  failed: "bg-status-failed",
  running: "bg-status-running motion-safe:animate-pulse",
  queued: "border border-muted-foreground",
  warning: "bg-status-warning",
};

const textClasses: Record<StatusTone, string> = {
  success: "",
  failed: "text-status-failed",
  running: "text-status-running",
  queued: "text-muted-foreground",
  warning: "text-status-warning",
};

export function statusTextClass(tone: StatusTone): string {
  return textClasses[tone];
}

export function StatusDot({ tone, className }: { tone: StatusTone; className?: string }) {
  return (
    <span
      aria-hidden
      className={cn("inline-block size-2 shrink-0 rounded-full", dotClasses[tone], className)}
    />
  );
}

type StatusLabelProps = {
  tone: StatusTone;
  children: ReactNode;
  className?: string;
};

// A dot and a word. The word is text, so the status never rests on colour alone.
export function StatusLabel({ tone, children, className }: StatusLabelProps) {
  return (
    <span className={cn("inline-flex items-center gap-2 whitespace-nowrap", className)}>
      <StatusDot tone={tone} />
      <span className={textClasses[tone]}>{children}</span>
    </span>
  );
}

type RunStatusTooltipProps = {
  status: RunStatus;
  /** The element that opens the hint. A link or a focusable span makes it reachable by keyboard. */
  children: ReactNode;
};

export function RunStatusTooltip({ status, children }: RunStatusTooltipProps) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>{children}</TooltipTrigger>
      <TooltipContent style={{ animation: "none" }}>{runStatusHints[status]}</TooltipContent>
    </Tooltip>
  );
}

type RunStatusLabelProps = {
  status: RunStatus;
  /** Opens the hint from the keyboard too: use it where nothing else around is a tab stop. */
  focusable?: boolean;
  className?: string;
};

export function RunStatusLabel({ status, focusable = false, className }: RunStatusLabelProps) {
  return (
    <RunStatusTooltip status={status}>
      <span tabIndex={focusable ? 0 : undefined}>
        <StatusLabel tone={runStatusTones[status]} className={className}>
          {runStatusLabels[status]}
        </StatusLabel>
      </span>
    </RunStatusTooltip>
  );
}
