import cronstrue from "cronstrue";

// Five fields, or six with seconds first, read in UTC. An expression it cannot read comes back as is.
export function cronWords(cron: string): string {
  let words: string;
  try {
    words = cronstrue.toString(cron, { use24HourTimeFormat: true });
  } catch {
    return cron;
  }

  const lastClock = [...words.matchAll(/\b\d{2}:\d{2}\b/g)].at(-1);
  if (lastClock === undefined) {
    return words;
  }

  const end = lastClock.index + lastClock[0].length;

  return `${words.slice(0, end)} UTC${words.slice(end)}`;
}
