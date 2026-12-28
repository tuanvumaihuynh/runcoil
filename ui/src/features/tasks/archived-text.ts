export function waitingRunsText(count: number): string {
  if (count === 0) {
    return "No Runs are waiting.";
  }

  return count === 1
    ? "1 Run waits for the Task to come back."
    : `${count.toLocaleString()} Runs wait for the Task to come back.`;
}
