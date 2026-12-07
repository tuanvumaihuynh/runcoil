import { runStatuses } from "@/features/runs/status";
import type { RunStatus } from "@/features/runs/status";

export const allStatuses = "all";

// What the toggle group shows as on: "All" while no status is set.
export function statusFilterValue(status: RunStatus[] | undefined): string[] {
  return status === undefined || status.length === 0 ? [allStatuses] : status;
}

// The statuses to filter by after a click. Turning "All" on clears the others; turning the last
// status off falls back to "All".
export function nextStatusFilter(
  current: RunStatus[] | undefined,
  next: string[],
): RunStatus[] | undefined {
  const before = statusFilterValue(current);
  if (next.includes(allStatuses) && !before.includes(allStatuses)) {
    return undefined;
  }

  const statuses = runStatuses.filter((status) => next.includes(status));

  return statuses.length === 0 ? undefined : statuses;
}
