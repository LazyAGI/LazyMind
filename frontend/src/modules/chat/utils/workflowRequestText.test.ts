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

it.each(['\n', '\r\n'])('preserves mismatched user JSON after stripping matching execution parameters (%j)', newline => {
  const brief = '按下面的配置示例制作 PPT';
  const userText = brief + newline + newline + 'Confirmed workflow parameters:' + newline + '{"slide_count":"8"}';
  const answers = { slide_count: '4' };
  const text = userText + newline + newline + 'Confirmed workflow parameters:' + newline + JSON.stringify(answers);
  expect(workflowIntentText(JSON.stringify({ text, clarification_values: answers }), true))
    .toBe(userText.replace(/\r\n/g, '\n'));
});

it('strips legacy parameters from plain PPT intent text with CRLF', () => {
  expect(workflowIntentText('制作 PPT\r\n\r\nConfirmed workflow parameters:\r\n{"slide_count":"4"}', true))
    .toBe('制作 PPT');
});
