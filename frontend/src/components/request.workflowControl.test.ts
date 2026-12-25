import { afterEach, expect, it } from "vitest";
import i18n from "@/i18n";
import { getLocalizedErrorMessage } from "./request";

afterEach(() => i18n.changeLanguage("zh-CN"));

it.each([
  ["zh-CN", "请发送一条新消息来控制工作流，不能重新生成上一条回复"],
  ["en-US", "Send a new message to control the workflow instead of regenerating the previous reply"],
])("explains why workflow controls require a new turn in %s", async (language, expected) => {
  await i18n.changeLanguage(language);
  const data = { code: 2004909, message: "workflow controls require a new user turn" };
  expect(getLocalizedErrorMessage({ response: { status: 400, data } })).toBe(expected);
});
