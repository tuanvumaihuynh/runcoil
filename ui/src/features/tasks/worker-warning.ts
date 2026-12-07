import { formatTimeAgo } from "@/lib/format";

type TaskWorkers = { liveWorkerCount: number; lastRegisteredAt: string };

// When no live Worker serves a Task, how long ago one last registered it. A Worker can stay
// connected long after it registered, so this is not when the last one left.
export function noLiveWorkerSince(task: TaskWorkers, now: Date): string | undefined {
  if (task.liveWorkerCount > 0) {
    return undefined;
  }

  // The Task can arrive between clock ticks, newer than now, which reads "just now".
  return `Last registered ${formatTimeAgo(task.lastRegisteredAt, now)}`;
}

export function noWorkerSummary(count: number): string {
  return count === 1 ? "1 Task has no live Worker" : `${count} Tasks have no live Worker`;
}
