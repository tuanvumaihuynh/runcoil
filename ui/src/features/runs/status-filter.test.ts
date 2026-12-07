import { describe, expect, it } from "vite-plus/test";

import { nextStatusFilter, statusFilterValue } from "@/features/runs/status-filter";

describe("statusFilterValue", () => {
  it("shows All while no status is set", () => {
    expect(statusFilterValue(undefined)).toEqual(["all"]);
    expect(statusFilterValue([])).toEqual(["all"]);
    expect(statusFilterValue(["failed"])).toEqual(["failed"]);
  });
});

describe("nextStatusFilter", () => {
  it("sets a status when All is on", () => {
    expect(nextStatusFilter(undefined, ["all", "failed"])).toEqual(["failed"]);
  });

  it("adds a second status", () => {
    expect(nextStatusFilter(["failed"], ["failed", "running"])).toEqual(["running", "failed"]);
  });

  it("clears the statuses when All is turned on", () => {
    expect(nextStatusFilter(["failed", "running"], ["failed", "running", "all"])).toBeUndefined();
  });

  it("falls back to All when the last status is turned off", () => {
    expect(nextStatusFilter(["failed"], [])).toBeUndefined();
  });

  it("stays on All when All is clicked again", () => {
    expect(nextStatusFilter(undefined, [])).toBeUndefined();
  });
});
