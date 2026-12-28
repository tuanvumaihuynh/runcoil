const openByDefaultMaxTasks = 20;

export function isAppOpen({
  choice,
  projectTaskCount,
  revealed,
}: {
  choice: boolean | undefined;
  projectTaskCount: number;
  // The App holds the current Task and was not closed since its page was opened.
  revealed: boolean;
}): boolean {
  return revealed || (choice ?? projectTaskCount <= openByDefaultMaxTasks);
}

export function appChoicesStorageKey(projectId: string): string {
  return `runcoil-open-apps:${projectId}`;
}

// A Map, so an App named like an Object member ("constructor") has no choice until one is made.
export function readAppChoices(projectId: string): Map<string, boolean> {
  try {
    const stored: unknown = JSON.parse(
      window.localStorage.getItem(appChoicesStorageKey(projectId)) ?? "{}",
    );
    return new Map(
      Object.entries(stored ?? {}).filter(
        (entry): entry is [string, boolean] => typeof entry[1] === "boolean",
      ),
    );
  } catch {
    return new Map();
  }
}

export function storeAppChoices(projectId: string, choices: ReadonlyMap<string, boolean>): void {
  try {
    window.localStorage.setItem(
      appChoicesStorageKey(projectId),
      JSON.stringify(Object.fromEntries(choices)),
    );
  } catch {
    // Ignored on purpose: the choice then lasts only until the tree is mounted again.
  }
}
