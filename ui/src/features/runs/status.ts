import type { components } from "@/api/schema";

export type RunStatus = components["schemas"]["RunStatus"];

export const runStatuses = [
  "queued",
  "running",
  "succeeded",
  "failed",
] as const satisfies readonly RunStatus[];

export const runStatusLabels: Record<RunStatus, string> = {
  queued: "Queued",
  running: "Running",
  succeeded: "Succeeded",
  failed: "Failed",
};

export type StatusTone = "success" | "failed" | "running" | "queued" | "warning";

export const runStatusTones: Record<RunStatus, StatusTone> = {
  queued: "queued",
  running: "running",
  succeeded: "success",
  failed: "failed",
};

export function hasRunEnded(status: RunStatus): boolean {
  return status === "succeeded" || status === "failed";
}

// What each status means and what happens next, for the badge's tooltip.
export const runStatusHints: Record<RunStatus, string> = {
  queued: "Waiting for a Worker that serves its Task to start it.",
  running:
    "A Worker started it and it has not ended. It stays Running while it sleeps, waits for an Event or waits to retry a failed Step.",
  succeeded: "Finished. Its output is saved and nothing else runs.",
  failed: "Ended with an error and will not run again. The error code says why.",
};

export type StepStatus = components["schemas"]["Step"]["status"];

export const stepStatusLabels: Record<StepStatus, string> = {
  succeeded: "Succeeded",
  failed: "Failed",
  timed_out: "Timed out",
};

export const stepStatusTones: Record<StepStatus, StatusTone> = {
  succeeded: "success",
  failed: "failed",
  timed_out: "warning",
};

export const stepStatusHints: Record<StepStatus, string> = {
  succeeded: "Finished and saved. A retry of the Run skips this Step and reuses its result.",
  failed: "Failed for good, so it is not tried again.",
  timed_out: "No Event arrived in time. The Run went on without one.",
};
