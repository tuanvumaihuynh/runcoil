import { Archive, TriangleAlert } from "lucide-react";
import { useState } from "react";
import type { ReactNode } from "react";

import type { components } from "@/api/schema";
import { Fact, FactGrid } from "@/components/fact";
import { IdChip } from "@/components/id-chip";
import { NotFound } from "@/components/not-found";
import { PageHeader } from "@/components/page-header";
import { RelativeTime } from "@/components/relative-time";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { RunStatusFilter } from "@/features/runs/components/run-status-filter";
import { StatusLabel } from "@/features/runs/components/run-status";
import { RunsTable } from "@/features/runs/components/runs-table";
import type { RunStatus } from "@/features/runs/status";
import { waitingRunsText } from "@/features/tasks/archived-text";
import { InvokeTaskDialog } from "@/features/tasks/components/invoke-task-dialog";
import { cronWords } from "@/features/tasks/cron";
import { delaysText, maxAttemptsText, retrySummary } from "@/features/tasks/retry-text";
import { useTask } from "@/features/tasks/queries";
import { noLiveWorkerSince } from "@/features/tasks/worker-warning";
import { useNow } from "@/hooks/use-now";
import { ApiError } from "@/lib/api-errors";
import { formatDateTime, formatTimeAgo } from "@/lib/format";
import { hasPermission } from "@/lib/permissions";
import { shortId } from "@/lib/short-id";

type TaskSchedule = components["schemas"]["TaskSchedule"];
type ProjectAccess = components["schemas"]["ProjectAccess"];

type TaskPageProps = {
  project: ProjectAccess;
  taskId: string;
};

const overlapLabels: Record<TaskSchedule["overlap"], string> = {
  skip: "Skip if running",
  allow: "Start on every tick",
};

function RunsEmpty({
  schedule,
  archived,
  now,
}: {
  schedule: TaskSchedule | undefined;
  archived: boolean;
  now: Date;
}) {
  const definition = "A Run is one execution of this Task.";

  if (archived) {
    return <>{definition} It is archived, so none starts.</>;
  }

  if (schedule === undefined) {
    return (
      <>
        {definition} Give it a schedule with <code className="font-mono">runcoil.Cron</code> to
        start Runs.
      </>
    );
  }

  if (schedule.pausedAt !== undefined) {
    return <>{definition} Its schedule is paused, so none starts.</>;
  }

  if (new Date(schedule.nextTickAt) <= now) {
    return <>{definition} Its next scheduled Run is due now.</>;
  }

  return (
    <>
      {definition} Its schedule starts the next one{" "}
      <RelativeTime value={schedule.nextTickAt} now={now} />.
    </>
  );
}

function nextRun(schedule: TaskSchedule, now: Date): ReactNode {
  if (schedule.pausedAt !== undefined) {
    return "Paused";
  }

  if (new Date(schedule.nextTickAt) <= now) {
    return "Due now";
  }

  return (
    <>
      Next run{" "}
      <RelativeTime value={schedule.nextTickAt} now={now} className="font-medium text-foreground" />
    </>
  );
}

function ScheduleCard({ schedule, now }: { schedule: TaskSchedule | undefined; now: Date }) {
  const paused = schedule?.pausedAt !== undefined;

  return (
    <Card size="sm">
      <CardHeader>
        <CardTitle className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
          Schedule
        </CardTitle>
        {schedule !== undefined && (
          <CardAction>
            <StatusLabel tone={paused ? "warning" : "success"} className="text-sm">
              {paused ? "Paused" : "Active"}
            </StatusLabel>
          </CardAction>
        )}
      </CardHeader>
      <CardContent>
        {schedule === undefined ? (
          <p className="text-muted-foreground">This Task has no schedule.</p>
        ) : (
          <>
            <div className="flex flex-col gap-0.5">
              <p className="text-base font-medium">{cronWords(schedule.cron)}</p>
              <p className="text-muted-foreground">
                Next tick {formatDateTime(schedule.nextTickAt)}
                {!paused && (
                  <>
                    {" ("}
                    <RelativeTime value={schedule.nextTickAt} now={now} />
                    {")"}
                  </>
                )}
              </p>
            </div>
            <FactGrid columns={2}>
              <Fact label="Cron (UTC)">
                <span className="font-mono">{schedule.cron}</span>
              </Fact>
              <Fact label="Overlap">{overlapLabels[schedule.overlap]}</Fact>
            </FactGrid>
          </>
        )}
      </CardContent>
    </Card>
  );
}

type TaskWorker = components["schemas"]["Task"]["workers"][number];

function WorkersCard({ workers, now }: { workers: TaskWorker[]; now: Date }) {
  return (
    <Card size="sm">
      <CardHeader>
        <CardTitle className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
          Live Workers
        </CardTitle>
        <CardAction className="text-sm text-muted-foreground">{workers.length} live</CardAction>
      </CardHeader>
      <CardContent>
        {workers.length === 0 ? (
          <p className="text-muted-foreground">No live Worker serves this Task.</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {workers.map((worker) => (
              <li key={worker.id} className="flex items-center justify-between gap-3">
                <StatusLabel tone="success">
                  <span title={worker.id} className="font-mono text-xs">
                    {shortId(worker.id)}
                  </span>
                </StatusLabel>
                <span className="text-xs text-muted-foreground">
                  {worker.slots} {worker.slots === 1 ? "slot" : "slots"} · heartbeat{" "}
                  {formatTimeAgo(worker.heartbeatAt, now)}
                </span>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}

export function TaskPage({ project, taskId }: TaskPageProps) {
  const projectId = project.id;
  const query = useTask(projectId, taskId);
  const { data: task } = query;
  const now = useNow();
  const [status, setStatus] = useState<RunStatus[]>();

  if (query.isError && task === undefined) {
    if (query.error instanceof ApiError && query.error.status === 404) {
      return <NotFound />;
    }

    return (
      <div className="flex flex-col items-start gap-3">
        <p role="alert" className="text-sm text-destructive">
          Could not load this task.
        </p>
        <Button variant="outline" onClick={() => void query.refetch()}>
          Try again
        </Button>
      </div>
    );
  }

  if (task === undefined) {
    return (
      <div className="flex w-full flex-col gap-6">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-24 w-full" />
      </div>
    );
  }

  const { schedule, archivedAt } = task;
  const noWorkerSince = noLiveWorkerSince(
    { liveWorkerCount: task.workers.length, lastRegisteredAt: task.lastRegisteredAt },
    now,
  );

  return (
    <div className="flex w-full flex-col gap-4">
      <PageHeader
        title={
          <>
            <span className="text-muted-foreground">{task.app} / </span>
            {task.name}
          </>
        }
        description="Check this Task's schedule, the Workers that serve it, and its Runs."
        describeInTooltip
        trailing={<IdChip id={task.id} />}
        actions={
          archivedAt === undefined &&
          hasPermission(project.permissions, "tasks:invoke") && (
            <InvokeTaskDialog projectId={projectId} task={task} />
          )
        }
        meta={
          <p className="mt-1 flex flex-wrap items-center gap-x-5 gap-y-1 text-sm text-muted-foreground">
            {schedule !== undefined && (
              <span className="flex items-center gap-2">
                {cronWords(schedule.cron)}
                <span className="rounded bg-muted px-1.5 py-px font-mono text-xs">
                  {schedule.cron}
                </span>
              </span>
            )}
            {schedule !== undefined && <span>{nextRun(schedule, now)}</span>}
            <span>
              Defaults{" "}
              <span className="font-medium text-foreground">{retrySummary(task.retry)}</span>
            </span>
          </p>
        }
      />

      {archivedAt !== undefined && (
        <Alert role="note">
          <Archive />
          <AlertTitle>Archived {formatDateTime(archivedAt)}</AlertTitle>
          <AlertDescription>
            No Worker registers this Task any more, so its schedule and Event triggers are off. It
            comes back when a Worker registers it again. {waitingRunsText(task.waitingRunCount)}
          </AlertDescription>
        </Alert>
      )}

      {archivedAt === undefined && noWorkerSince !== undefined && (
        // A note, not an alert: its age changes with the clock and should not interrupt a screen
        // reader each time.
        <Alert role="note">
          <TriangleAlert />
          <AlertDescription>
            No live Worker serves this Task, so its Runs cannot start. {noWorkerSince}.
          </AlertDescription>
        </Alert>
      )}

      <div className="grid gap-6 border-t pt-4 lg:grid-cols-[13fr_7fr]">
        <section className="flex min-w-0 flex-col gap-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
              Runs
            </h2>
            <RunStatusFilter value={status} onChange={setStatus} />
          </div>
          <RunsTable
            projectId={projectId}
            filter={{ taskId, status }}
            showTask={false}
            emptyMessage={
              status === undefined ? (
                <RunsEmpty schedule={schedule} archived={archivedAt !== undefined} now={now} />
              ) : undefined
            }
          />
        </section>

        <div className="flex min-w-0 flex-col gap-4 lg:self-start">
          <ScheduleCard schedule={schedule} now={now} />
          <WorkersCard workers={task.workers} now={now} />
          <Card size="sm">
            <CardHeader>
              <CardTitle className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
                Task defaults
              </CardTitle>
            </CardHeader>
            <CardContent>
              <FactGrid columns={2}>
                <Fact label="Max attempts">{maxAttemptsText(task.retry)}</Fact>
                <Fact label="Retry delays">{delaysText(task.retry)}</Fact>
                <Fact label="Start deadline">{task.startDeadline ?? "None"}</Fact>
                <Fact label="First registered">{formatDateTime(task.createdAt)}</Fact>
                <Fact label="Last registered">{formatDateTime(task.lastRegisteredAt)}</Fact>
              </FactGrid>
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  );
}
