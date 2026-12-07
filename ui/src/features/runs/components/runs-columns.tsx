import type { components } from "@/api/schema";
import { createDataTableColumnHelper } from "@/components/data-table";
import { RelativeTime } from "@/components/relative-time";
import { RunStatusLabel } from "@/features/runs/components/run-status";
import { runDuration } from "@/features/runs/duration";
import { formatDuration } from "@/lib/format";
import { shortId } from "@/lib/short-id";

type RunSummary = components["schemas"]["RunSummary"];

const columnHelper = createDataTableColumnHelper<RunSummary>();

export function runsColumns(now: Date, showTask = true) {
  return [
    columnHelper.display({
      id: "status",
      header: "Status",
      cell: ({ row }) => (
        <div className="flex items-center gap-2">
          <RunStatusLabel status={row.original.status} />
          {row.original.status === "failed" && row.original.errorCode !== undefined && (
            <span className="rounded border border-status-failed/30 bg-status-failed-tint px-1.5 py-px font-mono text-xs text-status-failed">
              {row.original.errorCode}
            </span>
          )}
        </div>
      ),
    }),
    ...(showTask
      ? [
          columnHelper.display({
            id: "task",
            header: "Task",
            cell: ({ row }) => (
              <span>
                <span className="text-muted-foreground">{row.original.task.app} / </span>
                <span className="font-medium">{row.original.task.name}</span>
              </span>
            ),
          }),
        ]
      : []),
    columnHelper.display({
      id: "created",
      header: "Created",
      cell: ({ row }) => (
        <RelativeTime
          value={row.original.createdAt}
          now={now}
          past
          className="text-muted-foreground"
        />
      ),
    }),
    columnHelper.display({
      id: "duration",
      header: () => <div className="text-right">Duration</div>,
      cell: ({ row }) => {
        const duration = runDuration(row.original, now);

        return (
          <div className="text-right tabular-nums">
            {duration === undefined ? (
              <span className="text-muted-foreground">—</span>
            ) : (
              formatDuration(duration)
            )}
          </div>
        );
      },
    }),
    columnHelper.display({
      id: "run",
      header: () => <div className="text-right">Run</div>,
      cell: ({ row }) => (
        <div title={row.original.id} className="text-right font-mono text-xs text-muted-foreground">
          {shortId(row.original.id)}
        </div>
      ),
    }),
  ];
}
