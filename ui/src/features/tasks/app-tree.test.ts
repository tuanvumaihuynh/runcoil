import { afterEach, describe, expect, it, vi } from "vite-plus/test";

import {
  appChoicesStorageKey,
  isAppOpen,
  readAppChoices,
  storeAppChoices,
} from "@/features/tasks/app-tree";

function stubStorage(storage: Partial<Storage>) {
  vi.stubGlobal("window", { localStorage: storage });
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("isAppOpen", () => {
  const app = { choice: undefined, projectTaskCount: 20, revealed: false };

  it("starts open with up to 20 Tasks in the project, closed with more", () => {
    expect(isAppOpen(app)).toBe(true);
    expect(isAppOpen({ ...app, projectTaskCount: 21 })).toBe(false);
  });

  it("lets the user's choice win over the default", () => {
    expect(isAppOpen({ ...app, choice: false })).toBe(false);
    expect(isAppOpen({ ...app, choice: true, projectTaskCount: 21 })).toBe(true);
  });

  it("opens the App of the current Task", () => {
    expect(isAppOpen({ choice: false, projectTaskCount: 21, revealed: true })).toBe(true);
  });
});

describe("app choices", () => {
  it("stores and reads the choices of each project", () => {
    const data = new Map<string, string>();
    stubStorage({
      getItem: (key) => data.get(key) ?? null,
      setItem: (key, value) => void data.set(key, value),
    });

    storeAppChoices("p1", new Map([["billing", false]]));

    expect(readAppChoices("p1")).toEqual(new Map([["billing", false]]));
    expect(readAppChoices("p2")).toEqual(new Map());
  });

  it("drops what is not a choice", () => {
    for (const stored of ["not json", "null", "3", '{"billing":"yes"}']) {
      stubStorage({ getItem: (key) => (key === appChoicesStorageKey("p1") ? stored : null) });

      expect(readAppChoices("p1")).toEqual(new Map());
    }
  });

  it("survives blocked storage", () => {
    const blocked = () => {
      throw new Error("blocked");
    };
    stubStorage({ getItem: blocked, setItem: blocked });

    expect(readAppChoices("p1")).toEqual(new Map());
    expect(() => storeAppChoices("p1", new Map([["billing", true]]))).not.toThrow();
  });
});
