import { Link } from "@tanstack/react-router";

import type { components } from "@/api/schema";
import { createDataTableColumnHelper } from "@/components/data-table";
import { RelativeTime } from "@/components/relative-time";
import { Badge } from "@/components/ui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { RunStatusTooltip, StatusLabel } from "@/features/runs/components/run-status";
import { runStatusLabels, runStatusTones } from "@/features/runs/status";
import { NoWorkerBadge } from "@/features/tasks/components/no-worker-badge";
import { cronWords } from "@/features/tasks/cron";
import { formatDateTime, formatTimeAgo } from "@/lib/format";

type TaskSummary = components["schemas"]["TaskSummary"];

const columnHelper = createDataTableColumnHelper<TaskSummary>();

export function tasksColumns(projectId: string, now: Date) {
  return [
    columnHelper.display({
      id: "task",
      header: "Task",
      cell: ({ row }) => (
        <Link
          to="/projects/$projectId/tasks/$taskId"
          params={{ projectId, taskId: row.original.id }}
          className="font-medium hover:underline"
        >
          {row.original.name}
        </Link>
      ),
    }),
    columnHelper.display({
      id: "app",
      header: "App",
      cell: ({ row }) => (
        <Badge variant="outline" className="font-mono font-normal">
          {row.original.app}
        </Badge>
      ),
    }),
    columnHelper.display({
      id: "schedule",
      header: "Schedule",
      cell: ({ row }) => {
        const { schedule } = row.original;
        if (schedule === undefined) {
          return <span className="text-muted-foreground">None</span>;
        }

        return (
          <Tooltip>
            <TooltipTrigger asChild>
              <span>
                {cronWords(schedule.cron)}
                <span className="text-muted-foreground">
                  {" · "}
                  {schedule.pausedAt !== undefined ? (
                    "Paused"
                  ) : new Date(schedule.nextTickAt) <= now ? (
                    <time
                      dateTime={schedule.nextTickAt}
                      title={formatDateTime(schedule.nextTickAt)}
                    >
                      Due now
                    </time>
                  ) : (
                    <RelativeTime value={schedule.nextTickAt} now={now} />
                  )}
                </span>
              </span>
            </TooltipTrigger>
            <TooltipContent style={{ animation: "none" }}>
              <span className="font-mono">{schedule.cron}</span>
            </TooltipContent>
          </Tooltip>
        );
      },
    }),
    columnHelper.display({
      id: "lastRun",
      header: "Last run",
      cell: ({ row }) => {
        const { lastRun } = row.original;
        if (lastRun === undefined) {
          return <span className="text-muted-foreground">No Runs yet</span>;
        }

        return (
          <span className="flex items-center gap-2">
            {/* The link is the tab stop, so it opens the status hint. */}
            <RunStatusTooltip status={lastRun.status}>
              <Link
                to="/projects/$projectId/runs/$runId"
                params={{ projectId, runId: lastRun.id }}
                aria-label={`Open the last run of ${row.original.name}: ${runStatusLabels[lastRun.status]}`}
                className="rounded-sm hover:underline"
              >
                <StatusLabel tone={runStatusTones[lastRun.status]}>
                  {runStatusLabels[lastRun.status]}
                </StatusLabel>
              </Link>
            </RunStatusTooltip>
            <RelativeTime
              value={lastRun.createdAt}
              now={now}
              past
              className="text-muted-foreground"
            />
          </span>
        );
      },
    }),
    columnHelper.display({
      id: "workers",
      header: () => <div className="text-right">Workers</div>,
      cell: ({ row }) => (
        <div className="flex justify-end">
          {row.original.liveWorkerCount === 0 && (
            <NoWorkerBadge since={formatTimeAgo(row.original.lastRegisteredAt, now)} />
          )}
        </div>
      ),
    }),
  ];
}
