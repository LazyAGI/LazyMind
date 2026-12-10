import { RoleTypes } from "@/modules/chat/constants/common";

export const MAX_CITE_MESSAGE_COUNT = 3;

export function buildCitedMessageText(text: string, citeMessages?: string[]) {
  const normalizedText = text.trim();
  const normalizedCiteMessages =
    citeMessages?.map((item) => item.trim()).filter(Boolean) ?? [];
  if (normalizedCiteMessages.length < 1) {
    return normalizedText;
  }
  const citedText = normalizedCiteMessages
    .map((citeMessage) => `<cite_message>${citeMessage}</cite_message>`)
    .join("\n");
  return `${citedText}\n${normalizedText}`;
}

export function splitCiteMessages(citeMessage?: string) {
  return (citeMessage || "")
    .split(/\n{2,}/)
    .map((item) => item.trim())
    .filter(Boolean);
}

export function findEditableUserMessageIndex(list: Array<{ role?: RoleTypes }>): number {
  const index = list.findLastIndex((msg) => msg?.role === RoleTypes.USER || msg?.role === RoleTypes.SYSTEM);
  return list[index]?.role === RoleTypes.USER ? index : -1;
}

export function getCiteMessages(message?: {
  cite_message?: string;
  cite_messages?: string[];
  inputs?: { input_type?: string; text?: string }[];
}) {
  if (Array.isArray(message?.cite_messages)) {
    return message.cite_messages.map((item) => item.trim()).filter(Boolean);
  }
  const textInput = message?.inputs?.find((input) => {
    const inputType = input?.input_type || "text";
    return inputType === "text" && typeof input?.text === "string";
  });
  const inputCites = Array.from(
    `${textInput?.text || ""}`.matchAll(/<cite_message>([\s\S]*?)<\/cite_message>/gi),
  )
    .map((match) => match[1]?.trim())
    .filter(Boolean);
  if (inputCites.length > 0) {
    return inputCites;
  }
  return splitCiteMessages(message?.cite_message);
}
