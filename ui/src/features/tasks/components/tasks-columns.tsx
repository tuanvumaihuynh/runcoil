import { Link } from "@tanstack/react-router";

import type { components } from "@/api/schema";
import { createDataTableColumnHelper } from "@/components/data-table";
import { RelativeTime } from "@/components/relative-time";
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
      cell: ({ row }) => {
        const { id, app, name, liveWorkerCount, lastRegisteredAt, archivedAt } = row.original;

        return (
          <div className="flex flex-col items-start gap-1">
            <Link
              to="/projects/$projectId/tasks/$taskId"
              params={{ projectId, taskId: id }}
              title={`${app} / ${name}`}
              className="max-w-80 truncate hover:underline"
            >
              <span className="text-muted-foreground">{app} / </span>
              <span className="font-medium">{name}</span>
            </Link>
            {archivedAt !== undefined && (
              <span className="text-muted-foreground">
                Archived <RelativeTime value={archivedAt} now={now} past />
              </span>
            )}
            {archivedAt === undefined && liveWorkerCount === 0 && (
              <NoWorkerBadge since={formatTimeAgo(lastRegisteredAt, now)} />
            )}
          </div>
        );
      },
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
              <span className="inline-flex flex-col items-start">
                <span>{cronWords(schedule.cron)}</span>
                <span className="text-muted-foreground">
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
          <div className="flex flex-col items-start">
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
          </div>
        );
      },
    }),
  ];
}
