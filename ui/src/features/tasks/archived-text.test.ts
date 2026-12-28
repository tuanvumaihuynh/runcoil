import { describe, expect, it } from "vite-plus/test";

import { waitingRunsText } from "@/features/tasks/archived-text";

describe("waitingRunsText", () => {
  it("counts the Runs", () => {
    expect(waitingRunsText(0)).toBe("No Runs are waiting.");
    expect(waitingRunsText(1)).toBe("1 Run waits for the Task to come back.");
    expect(waitingRunsText(12)).toBe("12 Runs wait for the Task to come back.");
  });
});
