import { describe, expect, it } from "vite-plus/test";

import type { components } from "@/api/schema";
import {
  axisLength,
  defaultStepId,
  pendingRow,
  queueWait,
  runStateText,
  sleepingStepId,
  stepKindLabels,
  stepState,
  stepsSummary,
  wakeText,
} from "@/features/runs/run-view";

type Run = components["schemas"]["Run"];
type Step = components["schemas"]["Step"];

const createdAt = "2026-11-16T08:00:00Z";
const now = new Date("2026-11-16T08:00:20Z");

function run(overrides: Partial<Run>): Run {
  return {
    id: "019a5b1e-7c2d-7000-8000-4b1d2c3e4f55",
    status: "running",
    task: { id: "019a5b1e-7c2d-7000-8000-4b1d2c3e4f54", app: "shop", name: "nightly-report" },
    createdAt,
    startedAt: createdAt,
    config: {},
    steps: [],
    ...overrides,
  };
}

function step(id: string, overrides: Partial<Step> = {}): Step {
  return {
    id,
    kind: "do",
    status: "succeeded",
    tryCount: 1,
    recordedAt: "2026-11-16T08:00:05Z",
    ...overrides,
  };
}

const sleeping = {
  reason: "sleep",
  readyAt: "2026-11-16T08:09:20Z",
  stepId: "cool-off",
  retryCount: 0,
} as const;

const waitingForEvent = {
  reason: "event",
  readyAt: "2026-11-16T08:09:20Z",
  stepId: "settled",
  eventName: "payment.settled",
  eventKey: "order. 42",
  retryCount: 0,
} as const;

describe("stepKindLabels", () => {
  it("names the SDK call of each kind", () => {
    expect(stepKindLabels).toEqual({
      do: "step.Do",
      sleep: "step.Sleep",
      wait: "step.WaitForEvent",
      send: "step.SendEvent",
    });
  });
});

describe("stepState", () => {
  it("reads a recorded sleep Step as sleeping until the Run wakes", () => {
    const slept = step("cool-off", { kind: "sleep", wakeAt: sleeping.readyAt });
    const asleep = run({ waiting: sleeping, steps: [slept] });

    expect(sleepingStepId(asleep)).toBe("cool-off");
    expect(stepState(asleep, slept)).toEqual({ label: "Sleeping", tone: "warning" });
    expect(stepState(run({ steps: [slept] }), slept)).toEqual({
      label: "Succeeded",
      tone: "success",
    });
    expect(
      sleepingStepId(run({ status: "failed", waiting: sleeping, steps: [slept] })),
    ).toBeUndefined();
  });

  it("does not read a timed-out wait as failed", () => {
    const wait = step("settled", { kind: "wait", status: "timed_out" });

    expect(stepState(run({ steps: [wait] }), wait)).toEqual({
      label: "Timed out",
      tone: "warning",
    });
    expect(defaultStepId([wait, step("b")])).toBe("b");
  });
});

describe("wakeText", () => {
  const slept = step("cool-off", { kind: "sleep", wakeAt: "2026-11-16T08:00:10Z" });

  it("says a Run still asleep past its wake time wakes", () => {
    expect(
      wakeText(run({ waiting: { ...sleeping, readyAt: slept.wakeAt! }, steps: [slept] }), slept),
    ).toBe("Wakes at");
  });

  it("does not pass the scheduled time off as the wake", () => {
    expect(wakeText(run({ steps: [slept, step("charge")] }), slept)).toBe("Scheduled to wake at");
  });

  it("does not leave a wake due on a Run that succeeded right after its sleep", () => {
    expect(
      wakeText(run({ status: "succeeded", endedAt: now.toISOString(), steps: [slept] }), slept),
    ).toBe("Scheduled to wake at");
  });

  it("does not claim a wake for a Run that ended while it slept", () => {
    expect(
      wakeText(run({ status: "failed", endedAt: now.toISOString(), steps: [slept] }), slept),
    ).toBe("Scheduled to wake at");
  });
});

describe("defaultStepId", () => {
  it("picks the failed Step", () => {
    const steps = [step("a"), step("b", { status: "failed", tryCount: 3 }), step("c")];
    expect(defaultStepId(steps)).toBe("b");
  });

  it("picks the last Step when none failed", () => {
    expect(defaultStepId([step("a"), step("b")])).toBe("b");
  });

  it("picks nothing without Steps", () => {
    expect(defaultStepId([])).toBeUndefined();
  });
});

describe("stepsSummary", () => {
  it("counts the Steps that took more than one try", () => {
    expect(stepsSummary([step("a"), step("b", { tryCount: 3 })])).toBe("2 recorded (1 retried)");
    expect(stepsSummary([step("a")])).toBe("1 recorded");
  });
});

describe("pendingRow", () => {
  it("counts down to the retry of a Step", () => {
    const value = run({
      waiting: {
        reason: "retry",
        readyAt: "2026-11-16T08:00:25Z",
        retryStepId: "sum-totals",
        retryCount: 2,
      },
    });
    expect(pendingRow(value, now)).toEqual({
      stepId: "sum-totals",
      title: "Retrying",
      detail: "Try 3 in 5s",
      at: "2026-11-16T08:00:25Z",
    });
  });

  it("names a Run that waits for a Worker", () => {
    const value = run({
      status: "queued",
      startedAt: undefined,
      waiting: { reason: "worker", readyAt: createdAt, retryCount: 0 },
    });
    expect(pendingRow(value, now)).toMatchObject({
      title: "Waiting for a Worker",
      stepId: undefined,
    });
  });

  it("adds the Step a ready retry waits to run", () => {
    const value = run({
      waiting: {
        reason: "worker",
        readyAt: "2026-11-16T08:00:17Z",
        retryStepId: "sum-totals",
        retryCount: 1,
      },
    });
    expect(pendingRow(value, now)).toMatchObject({
      stepId: "sum-totals",
      title: "Waiting for a Worker",
      detail: "Try 2, ready for 3s",
    });
  });

  it("marks the Step a Run sleeps on at its wake time", () => {
    expect(pendingRow(run({ waiting: sleeping }), now)).toEqual({
      stepId: "cool-off",
      title: "Sleeping",
      detail: "Wakes in 9m",
      at: sleeping.readyAt,
    });
  });

  it("marks the Step that waits for an Event at now", () => {
    expect(pendingRow(run({ waiting: waitingForEvent }), now)).toEqual({
      stepId: "settled",
      title: "Waiting for event",
      detail: "Key order. 42 · times out in 9m",
      at: now.toISOString(),
    });
  });

  it("has no row without a wait, or once the Run ended", () => {
    expect(pendingRow(run({}), now)).toBeUndefined();
    expect(
      pendingRow(
        run({
          status: "failed",
          waiting: { reason: "worker", readyAt: createdAt, retryCount: 0 },
        }),
        now,
      ),
    ).toBeUndefined();
  });
});

describe("runStateText", () => {
  it("says a retry and its countdown", () => {
    const value = run({
      waiting: {
        reason: "retry",
        readyAt: "2026-11-16T08:00:25Z",
        retryStepId: "sum-totals",
        retryCount: 2,
      },
    });
    expect(runStateText(value, now)).toBe("Retrying sum-totals · Try 3 in 5s");
  });

  it("says a sleep and when it wakes", () => {
    expect(runStateText(run({ waiting: sleeping }), now)).toBe(
      "Sleeping on cool-off · wakes in 9m",
    );
  });

  it("says the awaited Event and its whole key", () => {
    expect(runStateText(run({ waiting: waitingForEvent }), now)).toBe(
      "Waiting for payment.settled · Key order. 42 · times out in 9m",
    );
  });

  it("keeps the whole detail of an Event wait whose key holds a sentence break", () => {
    expect(runStateText(run({ waiting: { ...waitingForEvent, eventKey: "a. It b" } }), now)).toBe(
      "Waiting for payment.settled · Key a. It b · times out in 9m",
    );
  });

  it("keeps only the first sentence of a wait for a Worker", () => {
    const value = run({
      status: "queued",
      startedAt: undefined,
      waiting: {
        reason: "worker",
        readyAt: createdAt,
        retryCount: 0,
        startDeadlineAt: "2026-11-16T09:00:00Z",
      },
    });
    expect(runStateText(value, now)).toBe("Waiting for a Worker · for 20s");
  });

  it("names the Worker a Run is on", () => {
    const value = run({
      attempt: { workerId: "019a5b1e-7c2d-7000-8000-4b1d2c3e4f56", startedAt: createdAt },
    });
    expect(runStateText(value, now)).toBe("Running on Worker 019a5b1e…4f56 · for 20s");
  });

  it("is empty once the Run ended", () => {
    expect(runStateText(run({ status: "succeeded", endedAt: "2026-11-16T08:00:08Z" }), now)).toBe(
      undefined,
    );
  });
});

describe("queueWait", () => {
  it("is the time from created to started", () => {
    expect(queueWait({ createdAt, startedAt: "2026-11-16T08:00:07Z" })).toBe("7s");
    expect(queueWait({ createdAt })).toBeUndefined();
  });
});

describe("axisLength", () => {
  it("reaches the end of an ended Run", () => {
    const value = run({ status: "succeeded", endedAt: "2026-11-16T08:00:14Z" });
    expect(axisLength(value, undefined, now)).toBe(14_000);
  });

  it("grows to hold a retry that is not due yet", () => {
    const value = run({
      waiting: {
        reason: "retry",
        readyAt: "2026-11-16T08:00:25Z",
        retryStepId: "sum-totals",
        retryCount: 1,
      },
    });
    expect(axisLength(value, pendingRow(value, now), now)).toBe(25_000);
  });
});
