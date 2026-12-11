/** Only unwrap a complete native question reply. Other user text can quote the same tag. */
export function formatAgentQuestionReply(text?: string): string | undefined {
  const envelope = text?.trim().match(/^<send_user_message_question_reply>([\s\S]*)<\/send_user_message_question_reply>$/);
  if (!envelope) return;
  try {
    const entries: unknown = JSON.parse(envelope[1]);
    if (!Array.isArray(entries) || !entries.length) return;
    const pairs: string[] = [];
    for (const entry of entries) {
      if (typeof entry?.question !== 'string' || typeof entry.answer !== 'string') return;
      pairs.push(`${entry.question}\n${entry.answer}`);
    }
    return pairs.join('\n\n');
  } catch {
    return;
  }
}
