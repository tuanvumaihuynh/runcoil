import { describe, expect, it } from "vite-plus/test";

import { cronWords } from "@/features/tasks/cron";

describe("cronWords", () => {
  it("reads a six-field expression with seconds first", () => {
    expect(cronWords("*/20 * * * * *")).toBe("Every 20 seconds");
    expect(cronWords("0 30 4 * * *")).toBe("At 04:30 UTC");
  });

  it("reads a five-field expression and marks its time as UTC", () => {
    expect(cronWords("0 3 * * *")).toBe("At 03:00 UTC");
    expect(cronWords("0 4 * * 0")).toBe("At 04:00 UTC, only on Sunday");
  });

  it("keeps an expression it cannot read", () => {
    expect(cronWords("not a cron")).toBe("not a cron");
  });
});
