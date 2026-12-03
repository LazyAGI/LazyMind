export function workflowRequestText(context?: string, fallback = ''): string {
  if (!context?.trim()) return fallback;
  try {
    const value = JSON.parse(context);
    if (typeof value === 'string') return value;
    if (typeof value?.text !== 'string') return fallback;
    // Admission appends canonical answers for execution; they are not user prose.
    const marker = '\n\nConfirmed workflow parameters:\n';
    let text: string = value.text;
    let boundary = text.lastIndexOf(marker);
    while (value.clarification_values && boundary >= 0) {
      try {
        const appended = JSON.parse(text.slice(boundary + marker.length));
        const answers = value.clarification_values;
        if (appended && typeof appended === 'object' && !Array.isArray(appended)
          && Object.keys(appended).length === Object.keys(answers).length
          && Object.keys(appended).every(key => JSON.stringify(appended[key]) === JSON.stringify(answers[key]))) {
          text = text.slice(0, boundary);
          boundary = text.lastIndexOf(marker);
          continue;
        }
      } catch { /* Preserve unrecognized text verbatim. */ }
      break;
    }
    return text;
  } catch {
    return context;
  }
}

/** The intent dialog shows the original brief. The conversation retains the clarifying exchange. */
export function workflowIntentText(context?: string) {
  const text = workflowRequestText(context);
  const header = 'Original workflow request:\n';
  const end = text.indexOf('\n\nClarification answers:\n');
  return text.startsWith(header) && end > header.length ? text.slice(header.length, end) : text;
}
