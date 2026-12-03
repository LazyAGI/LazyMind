import { expect, it } from 'vitest';
import { workflowIntentText, workflowRequestText } from './workflowRequestText';

it('shows the original brief once and leaves clarifying answers in the request bubble', () => {
  const brief = '制作四页 PPT';
  const request = 'Original workflow request:\n' + brief + '\n\nClarification answers:\n纯色背景';
  const suffix = '\n\nConfirmed workflow parameters:\n{"pages":4}';
  const context = JSON.stringify({ text: request + suffix + suffix, clarification_values: { pages: 4 } });
  expect(workflowIntentText(context)).toBe(brief);
  expect(workflowRequestText(context)).toBe(request);
  expect(workflowIntentText(JSON.stringify({ text: brief + suffix, clarification_values: { pages: 5 } }))).toBe(brief + suffix);
});
