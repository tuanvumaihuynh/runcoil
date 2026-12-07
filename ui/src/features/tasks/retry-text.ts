import type { components } from "@/api/schema";

type RetryPolicy = components["schemas"]["RetryPolicy"];

export const serverDefault = "Server default";

export function maxAttemptsText(retry: RetryPolicy | undefined): string {
  return retry?.maxAttempts === undefined ? serverDefault : String(retry.maxAttempts);
}

export function delaysText(retry: RetryPolicy | undefined): string {
  return retry?.delays === undefined ? serverDefault : retry.delays.join(", ");
}

// "3 tries · 2s, 5s", with only the parts the Task sets.
export function retrySummary(retry: RetryPolicy | undefined): string {
  const parts = [
    retry?.maxAttempts === undefined
      ? undefined
      : `${retry.maxAttempts} ${retry.maxAttempts === 1 ? "try" : "tries"}`,
    retry?.delays === undefined ? undefined : retry.delays.join(", "),
  ].filter((part) => part !== undefined);

  return parts.length === 0 ? serverDefault : parts.join(" · ");
}
