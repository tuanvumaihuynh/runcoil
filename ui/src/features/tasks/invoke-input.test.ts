import { describe, expect, it } from "vite-plus/test";

import { invokeBody, invokeTaskSchema, isValidInput } from "@/features/tasks/invoke-input";

describe("invokeBody", () => {
  it("puts the input before the key", () => {
    expect(invokeBody('{"orderId": 42}', "k1")).toBe(
      '{"input":{"orderId": 42},"idempotencyKey":"k1"}',
    );
  });

  it("leaves the input out when the text is empty", () => {
    expect(invokeBody("", "k1")).toBe('{"idempotencyKey":"k1"}');
  });

  it("leaves the input out when the text is only whitespace", () => {
    expect(invokeBody(" \n\t ", "k1")).toBe('{"idempotencyKey":"k1"}');
  });

  it("keeps a big integer exactly", () => {
    const body = invokeBody('{"orderId": 12345678901234567890}', "k1");

    expect(body).toContain("12345678901234567890");
    expect(body).not.toContain("12345678901234567000");
  });

  it("sends null, which the server takes as no input", () => {
    expect(invokeBody("null", "k1")).toBe('{"input":null,"idempotencyKey":"k1"}');
  });

  it("escapes the key", () => {
    const body = invokeBody("", 'a"b\\c\n');

    expect(body).toBe('{"idempotencyKey":"a\\"b\\\\c\\n"}');
    expect(JSON.parse(body)).toEqual({ idempotencyKey: 'a"b\\c\n' });
  });

  it("builds JSON that parses back", () => {
    expect(JSON.parse(invokeBody('[1, "a"]', "k1"))).toEqual({
      input: [1, "a"],
      idempotencyKey: "k1",
    });
  });
});

describe("isValidInput", () => {
  it.each(["", "   ", "\n", "{}", '{"a": [1, 2]}', "42", "null", '"text"', "true"])(
    "accepts %j",
    (text) => {
      expect(isValidInput(text)).toBe(true);
    },
  );

  it.each(["{", "{'a': 1}", "undefined", '{"a": 1,}', "1 2"])("rejects %j", (text) => {
    expect(isValidInput(text)).toBe(false);
  });
});

describe("invokeTaskSchema", () => {
  it("says what is wrong with broken JSON", () => {
    const result = invokeTaskSchema.safeParse({ input: "{" });

    expect(result.error?.issues[0]?.message).toBe("Input is not valid JSON.");
  });
});
