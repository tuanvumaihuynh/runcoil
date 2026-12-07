import { TriangleAlert } from "lucide-react";
import type { ReactNode } from "react";

import { Badge } from "@/components/ui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { noWorkerSummary } from "@/features/tasks/worker-warning";

export function WarningBadge({ children }: { children: ReactNode }) {
  return (
    <Badge
      variant="outline"
      className="border-status-warning-border bg-status-warning-tint text-status-warning"
    >
      {children}
    </Badge>
  );
}

export function NoWorkerBadge({ since }: { since: string }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span>
          <WarningBadge>No live Worker · registered {since}</WarningBadge>
        </span>
      </TooltipTrigger>
      <TooltipContent className="max-w-72" style={{ animation: "none" }}>
        Its Runs cannot start until a Worker that serves it connects. A Run with a start deadline
        fails once the deadline passes.
      </TooltipContent>
    </Tooltip>
  );
}

export function NoWorkerSummary({ count }: { count: number }) {
  return (
    <WarningBadge>
      <TriangleAlert />
      {noWorkerSummary(count)}
    </WarningBadge>
  );
}
