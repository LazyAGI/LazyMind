import { describe, expect, it } from 'vitest';
import { buildChatMessageListFromHistory } from '../../utils/message';
import { collectMessageDeliveries } from './messageDeliveries';

const html = '<!doctype html><html data-lazymind-topic-explainer><head><title>KV cache</title></head><body><p>Published</p></body></html>';
const markdown = [
  'This is an actual publication.', '',
  '~~~html', html, '~~~',
].join('\n');
const lesson = { role: 'Assistant', history_id: 'h1', run_status: 'completed' as const, delta: markdown };
const reading = {
  role: 'Assistant', history_id: 'h2', run_status: 'completed' as const,
  delta: 'PagedAttention', exports: [{
    index: 0, title: 'PagedAttention', content_type: 'text/markdown', export_id: 'reading',
    filename: 'pagedattention-paper-reading.md', start: 0, end: 14,
  }],
};

describe('conversation deliveries from replies', () => {
  it('keeps completed HTML and Markdown under stable IDs on replay', () => {
    const deliveries = collectMessageDeliveries('c1', [lesson, reading, { ...lesson }], 'topic_explainer');
    expect(deliveries.map(item => [item.id, item.target.filename, item.target.content])).toEqual([
      ['h1:topic-explainer:0', 'KV-cache.html', html],
      ['reading', 'pagedattention-paper-reading.md', 'PagedAttention'],
    ]);
    const original = deliveries[0].target;
    expect(collectMessageDeliveries('c1', [{ ...lesson }], 'topic_explainer')[0].target).toEqual(original);
    expect(collectMessageDeliveries('c2', [{ ...lesson }], 'topic_explainer')[0].target.key).not.toEqual(original.key);
  });

  it('keeps incomplete, failed, user-authored and ordinary HTML out of the overview', () => {
    expect(collectMessageDeliveries('c1', [
      { ...lesson, run_status: undefined },
      { ...lesson, run_status: 'failed' },
      { ...lesson, role: 'User' },
      { ...lesson, delta: '~~~~markdown\n' + markdown + '\n~~~~' },
      { ...lesson, delta: '~~~html\n' + html },
      { ...lesson, delta: markdown.replace('data-lazymind-topic-explainer', '') },
    ], 'topic_explainer')).toEqual([]);
    expect(collectMessageDeliveries('c1', [lesson], undefined)).toEqual([]);
  });

  it('uses the visible lesson when the stream or history also contains tool activity', () => {
    const code = ['````html', html, '````'].join('\n');
    const raw = '<tp id="s">Preparing</tp><trp id="s">Done</trp>\n\n' + code +
      '\n\n<tp id="r">Checking</tp><trp id="r">Done</trp>\nSummary';
    const live = { ...lesson, role: 'assistant', delta: 'Summary', raw_delta: raw };
    const history = buildChatMessageListFromHistory([{ id: 'h1', query: 'Explain', result: raw }]);
    for (const messages of [[live], history]) {
      const targets = collectMessageDeliveries('c1', messages, 'topic_explainer').map(item => item.target);
      expect(targets).toEqual([expect.objectContaining({ filename: 'KV-cache.html', content: html })]);
    }
    // A separate display body takes precedence over any raw tool text.
    const display = markdown.replace('~~~html', '~~~HTM').replace('topic-explainer', 'technical-explainer');
    expect(collectMessageDeliveries('c1', [{ ...live, display_delta: display }], 'topic_explainer')[0]
      .target.content).toContain('data-lazymind-technical-explainer');
    expect(collectMessageDeliveries('c1', [
      { ...lesson, display_delta: 'Replaced' },
      { ...lesson, fork_read_only: true },
      { ...lesson, delta: '', raw_delta: '<trp id="example">\n' + code + '\n</trp>' },
    ], 'topic_explainer')).toEqual([]);
  });

  it('keeps same-name editions from different replies independently addressable', () => {
    const version = { ...lesson, history_id: 'h3', delta: markdown.replace('Published', 'Revised') };
    expect(collectMessageDeliveries('c1', [lesson, version], 'topic_explainer').map(item => item.target.content))
      .toEqual([html, html.replace('Published', 'Revised')]);
  });
});
