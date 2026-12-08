import { Link } from "@tanstack/react-router";
import { CircleAlert } from "lucide-react";
import { useState } from "react";
import type { ReactNode } from "react";

import { HelpTip } from "@/components/help-tip";
import { IdChip } from "@/components/id-chip";
import { NotFound } from "@/components/not-found";
import { PageHeader } from "@/components/page-header";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { RunStatusLabel } from "@/features/runs/components/run-status";
import { RunSteps } from "@/features/runs/components/run-steps";
import { StepInspector } from "@/features/runs/components/step-inspector";
import { runDuration } from "@/features/runs/duration";
import { useRun } from "@/features/runs/queries";
import {
  defaultStepId,
  pendingRow,
  queueWait,
  runStateText,
  stepsSummary,
} from "@/features/runs/run-view";
import { hasRunEnded } from "@/features/runs/status";
import { useNow } from "@/hooks/use-now";
import { ApiError } from "@/lib/api-errors";
import { formatDateTime, formatDuration } from "@/lib/format";
import { cn } from "@/lib/utils";

type RunPageProps = {
  projectId: string;
  runId: string;
};

function MetaItem({ label, children }: { label: string; children: ReactNode }) {
  return (
    <span className="text-muted-foreground">
      {label} <span className="font-medium text-foreground">{children}</span>
    </span>
  );
}

export function RunPage({ projectId, runId }: RunPageProps) {
  const query = useRun(projectId, runId);
  const { data: run } = query;
  // Every second until the Run ends: the Run refreshes faster than every ten seconds, so a slower
  // clock reads a new attempt as 0ms old, and a retry countdown must tick to read as one.
  const now = useNow(run !== undefined && !hasRunEnded(run.status) ? 1_000 : 10_000);
  const [picked, setPicked] = useState<string>();

  if (query.isError && run === undefined) {
    if (query.error instanceof ApiError && query.error.status === 404) {
      return <NotFound />;
    }

    return (
      <div className="flex flex-col items-start gap-3">
        <p role="alert" className="text-sm text-destructive">
          Could not load this run.
        </p>
        <Button variant="outline" onClick={() => void query.refetch()}>
          Try again
        </Button>
      </div>
    );
  }

  if (run === undefined) {
    return (
      <div className="flex w-full flex-col gap-6">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-24 w-full" />
      </div>
    );
  }

  const duration = runDuration(run, now);
  const wait = queueWait(run);
  const state = runStateText(run, now);
  const pending = pendingRow(run, now);
  const hasFailedStep = run.steps.some((step) => step.status === "failed");
  // A Step the Run no longer lists falls back to the default.
  const selectedId = run.steps.some((step) => step.id === picked)
    ? picked
    : defaultStepId(run.steps);
  const selected = run.steps.find((step) => step.id === selectedId);

  return (
    <div className="flex w-full flex-col gap-4">
      <div className="flex flex-col gap-4">
        <PageHeader
          leading={<RunStatusLabel status={run.status} focusable className="text-base" />}
          title={
            <>
              <span className="text-muted-foreground">{run.task.app} / </span>
              <Link
                to="/projects/$projectId/tasks/$taskId"
                params={{ projectId, taskId: run.task.id }}
                className="hover:underline"
              >
                {run.task.name}
              </Link>
            </>
          }
          description="Follow this Run as it records each Step; a retry runs it again and reuses the saved Steps."
          describeInTooltip
          trailing={<IdChip id={run.id} />}
          meta={
            <p className="mt-1 flex flex-wrap gap-x-5 gap-y-1 text-sm">
              <MetaItem label="Created">{formatDateTime(run.createdAt)}</MetaItem>
              {wait !== undefined && <MetaItem label="Queue wait">{wait}</MetaItem>}
              {duration !== undefined && (
                <MetaItem label="Duration">{formatDuration(duration)}</MetaItem>
              )}
              {run.endedAt === undefined ? (
                state !== undefined && (
                  <span
                    className={cn(
                      "min-w-0 font-medium wrap-anywhere",
                      run.waiting !== undefined && "text-status-warning",
                    )}
                  >
                    {state}
                  </span>
                )
              ) : (
                <MetaItem label="Ended">{formatDateTime(run.endedAt)}</MetaItem>
              )}
              {run.steps.length > 0 && <MetaItem label="Steps">{stepsSummary(run.steps)}</MetaItem>}
            </p>
          }
        />

        {query.isError && (
          <Alert variant="destructive">
            <AlertDescription>
              Could not refresh this run. What you see may be out of date.
            </AlertDescription>
            <AlertAction>
              <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
                Try again
              </Button>
            </AlertAction>
          </Alert>
        )}
      </div>

      <div className="grid border-t lg:grid-cols-[3fr_2fr]">
        <div className="flex min-w-0 flex-col gap-4 py-4 lg:pr-6">
          {run.status === "failed" && run.error !== undefined && !hasFailedStep && (
            <Alert variant="destructive" className="border-status-failed/30 bg-status-failed-tint">
              <CircleAlert />
              <AlertTitle className="font-mono">{run.error.code}</AlertTitle>
              <AlertDescription>{run.error.message}</AlertDescription>
            </Alert>
          )}
          <div className="-mb-2 flex items-center gap-1">
            <h2 className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
              Steps
            </h2>
            <HelpTip label="About Steps">
              Each dot marks when a Step was saved, measured from the Run's start.
            </HelpTip>
          </div>
          <div className="-mx-2">
            <RunSteps
              run={run}
              pending={pending}
              now={now}
              selectedId={selectedId}
              onSelect={setPicked}
            />
          </div>
        </div>
        <div className="min-w-0 border-t lg:border-t-0 lg:border-l">
          <StepInspector run={run} step={selected} now={now} />
        </div>
      </div>
    </div>
  );
}
