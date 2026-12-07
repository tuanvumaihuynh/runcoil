import { describe, expect, it } from "vite-plus/test";

import { retrySummary } from "@/features/tasks/retry-text";

describe("retrySummary", () => {
  it("joins the tries and the delays", () => {
    expect(retrySummary({ maxAttempts: 3, delays: ["2s", "5s"] })).toBe("3 tries · 2s, 5s");
  });

  it("names only what the Task sets", () => {
    expect(retrySummary({ maxAttempts: 1 })).toBe("1 try");
    expect(retrySummary({ delays: ["30s"] })).toBe("30s");
  });

  it("falls back to the server default", () => {
    expect(retrySummary(undefined)).toBe("Server default");
    expect(retrySummary({})).toBe("Server default");
  });
});
