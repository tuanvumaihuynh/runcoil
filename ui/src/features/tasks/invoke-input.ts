import { z } from "zod";

export function hasInput(text: string): boolean {
  return text.trim() !== "";
}

export function isValidInput(text: string): boolean {
  if (!hasInput(text)) {
    return true;
  }

  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

export const invokeTaskSchema = z.object({
  input: z.string().refine(isValidInput, "Input is not valid JSON."),
});

export type InvokeTaskValues = z.infer<typeof invokeTaskSchema>;

// The input text goes into the body as typed: parsing and stringifying it would turn
// 12345678901234567890 into 12345678901234567000. Check it with isValidInput first.
export function invokeBody(inputText: string, idempotencyKey: string): string {
  const input = hasInput(inputText) ? `"input":${inputText},` : "";

  return `{${input}"idempotencyKey":${JSON.stringify(idempotencyKey)}}`;
}
