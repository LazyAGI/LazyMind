export function stripConfirmedParameters(text: string, answers?: Record<string, unknown>): string {
  // Admission appends canonical answers for execution; they are not user prose.
  const marker = '\n\nConfirmed workflow parameters:\n';
  let boundary = text.lastIndexOf(marker);
  while (boundary >= 0) {
    try {
      const appended = JSON.parse(text.slice(boundary + marker.length));
      if (appended && typeof appended === 'object' && !Array.isArray(appended)
        && (!answers || (Object.keys(appended).length === Object.keys(answers).length
        && Object.keys(appended).every(key => JSON.stringify(appended[key]) === JSON.stringify(answers[key]))))) {
        text = text.slice(0, boundary);
        boundary = text.lastIndexOf(marker);
        continue;
      }
    } catch { /* Preserve unrecognized text verbatim. */ }
    break;
  }
  return text;
}

export function workflowRequestText(context?: string, fallback = '', stripLegacyParameters = false, normalizeLineEndings = false): string {
  if (!context?.trim()) return fallback;
  const normalize = (text: string) => normalizeLineEndings ? text.replace(/\r\n/g, '\n') : text;
  const legacyText = (text: string) => normalizeLineEndings && stripLegacyParameters
    ? stripConfirmedParameters(normalize(text)) : normalize(text);
  try {
    const value = JSON.parse(context);
    if (typeof value === 'string') return legacyText(value);
    if (typeof value?.text !== 'string') return fallback;
    const text = normalize(value.text);
    return value.clarification_values || stripLegacyParameters
      ? stripConfirmedParameters(text, value.clarification_values)
      : text;
  } catch {
    return legacyText(context);
  }
}

/** The intent dialog shows the original brief. The conversation retains the clarifying exchange. */
export function workflowIntentText(context?: string, normalizeLineEndings = false) {
  const text = workflowRequestText(context, '', true, normalizeLineEndings);
  const header = 'Original workflow request:\n';
  const end = text.indexOf('\n\nClarification answers:\n');
  return text.startsWith(header) && end > header.length ? text.slice(header.length, end) : text;
}
