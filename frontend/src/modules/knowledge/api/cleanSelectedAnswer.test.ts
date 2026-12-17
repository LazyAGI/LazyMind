import { it, expect } from "vitest";
import { cleanSelectedAnswer } from "./cleanSelectedAnswer";

it("removes completed and partial tool events without losing preceding answer text", () => {
  const first = '已知。<tp id="call">正在查阅</tp><tool_call>{"terms":"query"}</tool_call><trp>完成</trp>';
  expect(cleanSelectedAnswer(first + '<tool_result>{"result":"private')).toBe("已知。");
  expect(cleanSelectedAnswer(first + '<tool_result>{"result":1}</tool_result>继续。')).toBe("已知。继续。");
});
it("closes emphasis after Chinese punctuation without rewriting code examples", () => {
  expect(cleanSelectedAnswer("**缺失。**不能推断。 `**缺失。**不能`")).toBe("**缺失。** 不能推断。 `**缺失。**不能`");
});
