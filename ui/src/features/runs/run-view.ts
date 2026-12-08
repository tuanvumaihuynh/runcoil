import type { components } from "@/api/schema";
import {
  countdown,
  elapsed,
  eventDetail,
  runLifecycle,
  sleepDetail,
  tryOf,
} from "@/features/runs/lifecycle";
import { hasRunEnded, stepStatusLabels, stepStatusTones } from "@/features/runs/status";
import type { StatusTone } from "@/features/runs/status";
import { formatDuration } from "@/lib/format";

type Run = components["schemas"]["Run"];
type Step = components["schemas"]["Step"];

// Steps are dated from here: when the Run started, or was created while it waits to start.
export function runOrigin(run: Pick<Run, "startedAt" | "createdAt">): string {
  return run.startedAt ?? run.createdAt;
}

// What the inspector shows first: the Step that failed, else the last one recorded.
export function defaultStepId(steps: Step[]): string | undefined {
  return (steps.find((step) => step.status === "failed") ?? steps.at(-1))?.id;
}

export const stepKindLabels: Record<Step["kind"], string> = {
  do: "step.Do",
  sleep: "step.Sleep",
  wait: "step.WaitForEvent",
  send: "step.SendEvent",
};

// The server records a sleep Step as succeeded when the sleep starts.
export function sleepingStepId(run: Run): string | undefined {
  return !hasRunEnded(run.status) && run.waiting?.reason === "sleep"
    ? run.waiting.stepId
    : undefined;
}

export function wakeText(run: Run, step: Step): "Wakes" | "Woke" | "Wake due" {
  if (step.id === sleepingStepId(run)) {
    return "Wakes";
  }

  const index = run.steps.findIndex((recorded) => recorded.id === step.id);
  const movedOn = index !== -1 && index < run.steps.length - 1;

  return movedOn || !hasRunEnded(run.status) ? "Woke" : "Wake due";
}

export function stepState(run: Run, step: Step): { label: string; tone: StatusTone } {
  return step.id === sleepingStepId(run)
    ? { label: "Sleeping", tone: "warning" }
    : { label: stepStatusLabels[step.status], tone: stepStatusTones[step.status] };
}

// "3 recorded", with how many needed more than one try.
export function stepsSummary(steps: Step[]): string {
  const retried = steps.filter((step) => step.tryCount > 1).length;

  return retried === 0
    ? `${steps.length} recorded`
    : `${steps.length} recorded (${retried} retried)`;
}

export type PendingRow = {
  /** The Step being retried, slept on or waited on, when there is one. */
  stepId?: string;
  title: "Retrying" | "Sleeping" | "Waiting for event" | "Waiting for a Worker";
  detail?: string;
  /** When the next try or the wake-up is due, or now while the Run waits for an Event or a Worker. */
  at: string;
};

// What the Run waits for, as a row after the recorded Steps.
export function pendingRow(run: Run, now: Date): PendingRow | undefined {
  const { waiting } = run;
  if (waiting === undefined || hasRunEnded(run.status)) {
    return undefined;
  }

  if (waiting.reason === "sleep") {
    return {
      stepId: waiting.stepId,
      title: "Sleeping",
      detail: sleepDetail(waiting, now),
      at: waiting.readyAt,
    };
  }

  if (waiting.reason === "event") {
    return {
      stepId: waiting.stepId,
      title: "Waiting for event",
      detail: eventDetail(waiting, now),
      at: now.toISOString(),
    };
  }

  if (waiting.reason === "retry") {
    if (waiting.retryStepId === undefined) {
      return undefined;
    }

    return {
      stepId: waiting.retryStepId,
      title: "Retrying",
      detail: `${tryOf(waiting)} ${countdown(waiting.readyAt, now)}`,
      at: waiting.readyAt,
    };
  }

  return {
    stepId: waiting.retryStepId,
    title: "Waiting for a Worker",
    detail:
      waiting.retryStepId === undefined
        ? undefined
        : `${tryOf(waiting)}, ready for ${elapsed(waiting.readyAt, now)}`,
    at: now.toISOString(),
  };
}

// Where a Run that has not ended is now, for the line under its title.
export function runStateText(run: Run, now: Date): string | undefined {
  if (hasRunEnded(run.status)) {
    return undefined;
  }

  const entry = runLifecycle(run, now).at(-1);
  if (entry === undefined) {
    return undefined;
  }

  // Only the first sentence: the start deadline note is too long for one line.
  const first = run.waiting?.reason === "worker" ? entry.detail?.split(". It ")[0] : entry.detail;
  const detail = first?.replace(/^(For|Wakes) /, (word) => word.toLowerCase());

  return detail === undefined ? entry.title : `${entry.title} · ${detail}`;
}

export function queueWait(run: Pick<Run, "startedAt" | "createdAt">): string | undefined {
  if (run.startedAt === undefined) {
    return undefined;
  }

  return formatDuration(new Date(run.startedAt).getTime() - new Date(run.createdAt).getTime());
}

// Milliseconds from the origin, never below zero.
export function offsetFrom(origin: string, at: string): number {
  return Math.max(0, new Date(at).getTime() - new Date(origin).getTime());
}

// The length of the axis: the Run's time so far, widened to hold every dot.
export function axisLength(run: Run, pending: PendingRow | undefined, now: Date): number {
  const origin = runOrigin(run);
  const end = run.endedAt === undefined ? now.toISOString() : run.endedAt;
  const offsets = [
    offsetFrom(origin, end),
    ...run.steps.map((step) => offsetFrom(origin, step.recordedAt)),
    ...(pending === undefined ? [] : [offsetFrom(origin, pending.at)]),
  ];

  return Math.max(1, ...offsets);
}

const timeOfDayFormat = new Intl.DateTimeFormat(undefined, { timeStyle: "medium" });

export function timeOfDay(value: string): string {
  return timeOfDayFormat.format(new Date(value));
}
