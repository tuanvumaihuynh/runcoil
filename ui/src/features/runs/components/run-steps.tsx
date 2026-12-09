import type { components } from "@/api/schema";
import { Badge } from "@/components/ui/badge";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { StatusDot, statusTextClass } from "@/features/runs/components/run-status";
import { countdown } from "@/features/runs/lifecycle";
import { axisLength, offsetFrom, runOrigin, sleepingStepId } from "@/features/runs/run-view";
import type { PendingRow } from "@/features/runs/run-view";
import { stepStatusLabels, stepStatusTones } from "@/features/runs/status";
import type { StatusTone } from "@/features/runs/status";
import { formatDuration } from "@/lib/format";
import { cn } from "@/lib/utils";

type Run = components["schemas"]["Run"];
type Step = components["schemas"]["Step"];

export function TriesChip({ step }: { step: Pick<Step, "status" | "tryCount"> }) {
  const failed = step.status === "failed";

  return (
    <Badge
      variant="outline"
      className={cn(
        "h-4 rounded px-1.5 text-[11px] font-normal",
        failed
          ? "border-status-failed/30 bg-status-failed-tint text-status-failed"
          : "text-muted-foreground",
      )}
    >
      {step.tryCount === 1 ? "1 try" : `${step.tryCount} tries`}
    </Badge>
  );
}

type RunStepsProps = {
  run: Run;
  pending: PendingRow | undefined;
  now: Date;
  selectedId: string | undefined;
  onSelect: (id: string) => void;
};

export function RunSteps({ run, pending, now, selectedId, onSelect }: RunStepsProps) {
  if (run.steps.length === 0 && pending === undefined) {
    return <p className="text-sm text-muted-foreground">No Steps recorded yet.</p>;
  }

  const origin = runOrigin(run);
  const total = axisLength(run, pending, now);
  const percent = (at: string) => `${Math.min(100, (offsetFrom(origin, at) / total) * 100)}%`;
  const sleeping = sleepingStepId(run);
  const recorded = run.steps.filter((step) => step.id !== sleeping);
  const asleep = run.steps.find((step) => step.id === sleeping);

  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead className="w-8 pl-3 text-xs font-normal text-muted-foreground">#</TableHead>
          <TableHead className="text-xs font-normal text-muted-foreground">Step</TableHead>
          <TableHead className="w-[45%] text-xs font-normal text-muted-foreground">
            <div className="mx-1.5 flex justify-between tabular-nums">
              <span>0</span>
              <span className="hidden md:inline">{formatDuration(total / 3)}</span>
              <span className="hidden md:inline">{formatDuration((total * 2) / 3)}</span>
              <span>{formatDuration(total)}</span>
            </div>
          </TableHead>
          <TableHead className="pr-3 text-right text-xs font-normal text-muted-foreground">
            At
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {recorded.map((step, index) => (
          <StepRow
            key={step.id}
            step={step}
            index={index + 1}
            selected={step.id === selectedId}
            left={percent(step.recordedAt)}
            offset={offsetFrom(origin, step.recordedAt)}
            onSelect={onSelect}
          />
        ))}
        {pending !== undefined && (
          <PendingStepRow
            pending={pending}
            index={recorded.length + 1}
            left={percent(pending.at)}
            now={now}
            selected={asleep !== undefined && asleep.id === selectedId}
            onSelect={asleep === undefined ? undefined : () => onSelect(asleep.id)}
          />
        )}
      </TableBody>
    </Table>
  );
}

const accent = {
  selected: "[&>td:first-child]:shadow-[inset_2px_0_0_0_var(--foreground)]",
  failed: "[&>td:first-child]:shadow-[inset_2px_0_0_0_var(--status-failed)]",
  pending: "[&>td:first-child]:shadow-[inset_2px_0_0_0_var(--status-warning)]",
};

type StepRowProps = {
  step: Step;
  index: number;
  selected: boolean;
  left: string;
  offset: number;
  onSelect: (id: string) => void;
};

function StepRow({ step, index, selected, left, offset, onSelect }: StepRowProps) {
  const failed = step.status === "failed";
  const tone = stepStatusTones[step.status];
  const retried = step.kind === "do" && step.tryCount > 1;

  return (
    <TableRow
      data-state={selected ? "selected" : undefined}
      onClick={() => onSelect(step.id)}
      className={cn(
        "cursor-pointer",
        failed &&
          "bg-status-failed-tint hover:bg-status-failed-tint data-[state=selected]:bg-status-failed-tint",
        selected && (failed ? accent.failed : accent.selected),
      )}
    >
      <TableCell className="pl-3 text-muted-foreground tabular-nums">{index}</TableCell>
      <TableCell>
        <div className="flex flex-col gap-1">
          <span className="flex items-center gap-2">
            <StatusDot tone={tone} />
            <button
              type="button"
              aria-pressed={selected}
              onClick={(event) => {
                event.stopPropagation();
                onSelect(step.id);
              }}
              className={cn(
                "rounded-sm font-mono text-[13px] outline-none focus-visible:ring-2 focus-visible:ring-ring/50",
                statusTextClass(tone),
              )}
            >
              {step.id}
            </button>
          </span>
          {(step.status !== "succeeded" || retried) && (
            <span className="flex items-center gap-1.5 pl-4 text-xs text-muted-foreground">
              {retried && <TriesChip step={step} />}
              {step.status !== "succeeded" && <span>{stepStatusLabels[step.status]}</span>}
            </span>
          )}
        </div>
      </TableCell>
      <TableCell>
        <Axis left={left} tone={tone} />
      </TableCell>
      <TableCell className="pr-3 text-right text-muted-foreground tabular-nums">
        +{formatDuration(offset)}
      </TableCell>
    </TableRow>
  );
}

type PendingStepRowProps = {
  pending: PendingRow;
  index: number;
  left: string;
  now: Date;
  selected: boolean;
  onSelect?: () => void;
};

function PendingStepRow({ pending, index, left, now, selected, onSelect }: PendingStepRowProps) {
  const due =
    pending.title === "Retrying" || pending.title === "Sleeping" ? countdown(pending.at, now) : "";
  const name = pending.stepId ?? pending.title;

  return (
    <TableRow
      data-state={selected ? "selected" : undefined}
      onClick={onSelect}
      className={cn(
        "bg-status-warning-tint hover:bg-status-warning-tint data-[state=selected]:bg-status-warning-tint",
        onSelect !== undefined && "cursor-pointer",
        accent.pending,
      )}
    >
      <TableCell className="pl-3 text-muted-foreground tabular-nums">{index}</TableCell>
      <TableCell>
        <div className="flex flex-col gap-1 text-status-warning">
          <span className="flex items-center gap-2">
            <span
              aria-hidden
              className="inline-block size-2 shrink-0 rounded-full border border-dashed border-status-warning"
            />
            {onSelect === undefined ? (
              <span className={cn(pending.stepId !== undefined && "font-mono text-[13px]")}>
                {name}
              </span>
            ) : (
              <button
                type="button"
                aria-pressed={selected}
                onClick={(event) => {
                  event.stopPropagation();
                  onSelect();
                }}
                className="rounded-sm font-mono text-[13px] outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
              >
                {name}
              </button>
            )}
          </span>
          {pending.stepId !== undefined && (
            <span className="flex flex-wrap items-center gap-1.5 pl-4 text-xs">
              {pending.detail !== undefined && (
                <Badge
                  variant="outline"
                  className="h-auto min-h-4 shrink justify-start rounded border-status-warning-border px-1.5 text-[11px] font-normal wrap-anywhere whitespace-normal text-status-warning"
                >
                  {pending.detail}
                </Badge>
              )}
              <span>{pending.title}</span>
            </span>
          )}
        </div>
      </TableCell>
      <TableCell>
        <Axis left={left} pending />
      </TableCell>
      <TableCell className="pr-3 text-right text-status-warning tabular-nums">
        {due.startsWith("in ") ? due : "now"}
      </TableCell>
    </TableRow>
  );
}

type AxisProps = {
  left: string;
  tone?: StatusTone;
  pending?: boolean;
};

function Axis({ left, tone = "warning", pending = false }: AxisProps) {
  return (
    <div aria-hidden className="relative mx-1.5 h-4 min-w-16">
      <div
        className={cn(
          "absolute inset-x-0 top-1/2 h-px",
          pending ? "bg-status-warning-border" : "bg-border",
        )}
      />
      <span className="absolute top-1/2 -translate-x-1/2 -translate-y-1/2" style={{ left }}>
        {pending ? (
          <span className="block size-2.5 rounded-full border border-dashed border-status-warning bg-status-warning-tint" />
        ) : (
          <StatusDot tone={tone} className="size-2.5" />
        )}
      </span>
    </div>
  );
}
