import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { MarkdownArtifactEditor } from './MarkdownArtifactEditor';

afterEach(() => vi.unstubAllGlobals());

describe('MarkdownArtifactEditor real Markdown parsing', () => {
  it('folds nested document sections in preview and opens all text for editing', async () => {
    const markdown = '前言\n\n## 背景\n\n背景正文\n\n### 细节\n\n细节正文\n\n## 结论\n\n结论正文';
    const save = vi.fn();
    render(<MarkdownArtifactEditor markdown={markdown} sourceRevision={1} onSave={save} />);

    const details = await screen.findByRole('button', { name: /细节/, expanded: true });
    fireEvent.click(details);
    expect(screen.getByText('细节正文')).not.toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: /背景/, expanded: true }));
    expect(screen.getByText('背景正文')).not.toBeVisible();
    expect(screen.getByText('前言')).toBeVisible();
    expect(screen.getByText('结论正文')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: /背景/, expanded: false }));
    expect(screen.getByText('背景正文')).toBeVisible();
    expect(screen.getByText('细节正文')).not.toBeVisible();

    fireEvent.click(screen.getByRole('button', { name: '编辑文本' }));
    expect(screen.getByText('细节正文')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '退出编辑' }));
    expect(await screen.findByRole('button', { name: '编辑文本' })).toBeEnabled();
    expect(save).not.toHaveBeenCalled();
  });

  it('keeps unheaded documents in the card without treating ordinary labels as sections', () => {
    const { container } = render(<MarkdownArtifactEditor markdown={'风格：纪实\n\n一段正文'}
      sourceRevision={1} onSave={vi.fn()} />);
    expect(screen.getByRole('group', { name: 'Markdown 文档' })).toContainElement(screen.getByText('一段正文'));
    expect(container.querySelector('.mdxeditor-root-contenteditable [aria-expanded]')).toBeNull();
    expect(screen.getByText('风格：纪实')).toBeVisible();
  });

  it.each(['img', 'spring', 'sup', 'sub', 'u', 'code', 'a'])('renders a bare <%s> in a material summary as text', async (tag) => {
    const onSave = vi.fn(async () => 2);
    const { container } = render(
      <MarkdownArtifactEditor
        markdown={`# 素材收集结果\n\n页面 HTML 作为前景 <${tag}> 嵌入（叠蒙版使用）。\n\n## 后续步骤\n\n继续生成页面。`}
        sourceRevision={1}
        onSave={onSave}
      />,
    );

    await waitFor(() => expect(container.querySelector('h1')).toHaveTextContent('素材收集结果'));
    expect(container.querySelector('.mdxeditor-root-contenteditable'))
      .toHaveTextContent(`页面 HTML 作为前景 <${tag}> 嵌入（叠蒙版使用）。`);
    expect(container.querySelector('h2')).toHaveTextContent('后续步骤');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    const options = container.querySelector('details.writer-document-options')!;
    options.setAttribute('open', '');
    fireEvent(options, new Event('toggle'));
    fireEvent.click(screen.getByRole('button', { name: '查看源码' }));
    expect(screen.getByRole('textbox', { name: '查看源码' }).getAttribute('readonly')).not.toBeNull();
    expect(screen.getByRole('textbox', { name: '查看源码' })).toHaveValue(
      `# 素材收集结果\n\n页面 HTML 作为前景 <${tag}> 嵌入（叠蒙版使用）。\n\n## 后续步骤\n\n继续生成页面。`,
    );
    expect(onSave).not.toHaveBeenCalled();
  });

  it('preserves real images, links, anchors and code alongside literal tags', async () => {
    // jsdom does not load images; complete only the image preload, keeping the
    // real MDX parser, image plugin and rendered image attributes under test.
    vi.stubGlobal('Image', class {
      onload?: () => void;
      set src(_value: string) { queueMicrotask(() => this.onload?.()); }
    });
    const markdown = [
      '# 素材',
      '',
      '标签示例 <spring> 与 <img>。',
      '',
      '行内代码：`<spring>`、`<img>`。',
      '',
      '```html',
      '<spring>',
      '<img>',
      '```',
      '',
      '<a id="paper-ref-1" />',
      '',
      '[参考来源](#paper-ref-1) 与 [外部来源](https://example.com)。',
      '',
      '![素材图](</static-files/material.png>)',
      '',
      '<img src="/static-files/preview.png" alt="预览图" />',
      '',
      '保留 <u>下划线</u> 和 x<sup>2</sup>。',
    ].join('\n');
    const { container } = render(
      <MarkdownArtifactEditor
        markdown={markdown}
        sourceRevision={1}
        onSave={vi.fn(async () => 2)}
        resolveImageUrl={async (url) => url}
      />,
    );

    await waitFor(() => expect(container.querySelector('h1')).toHaveTextContent('素材'));
    const content = container.querySelector('.mdxeditor-root-contenteditable')!;
    expect(content).toHaveTextContent('标签示例 <spring> 与 <img>。');
    expect(content.querySelector('code')).toHaveTextContent('<spring>');
    expect(content.querySelector('[id="paper-ref-1"]')).toBeInTheDocument();
    expect(content.querySelector('a[href="#paper-ref-1"]')).toHaveTextContent('参考来源');
    expect(content.querySelector('a[href="https://example.com"]')).toHaveTextContent('外部来源');
    await waitFor(() => expect(content.querySelector('img[alt="素材图"]'))
      .toHaveAttribute('src', '/static-files/material.png'));
    expect(content.querySelector('img[alt="预览图"]')).toHaveAttribute('src', '/static-files/preview.png');
    expect(content.querySelector('[class*="underline"]')).toHaveTextContent('下划线');
    expect(content.querySelector('sup')).toHaveTextContent('2');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('distinguishes unmatched examples from paired formatting and ignores code/comment tag pairs', () => {
    const { container } = render(<MarkdownArtifactEditor sourceRevision={1} onSave={vi.fn()}
      markdown={'示例 <sup>，实际 x<sup>2</sup>，独立结束标签 </u>。\n\n<u>跨行\n下划线</u>\n\n示例 <sub>，代码 `</sub>`，<!-- </sub> --> 备注。'} />);
    const content = container.querySelector('.mdxeditor-root-contenteditable')!;
    expect(content).toHaveTextContent('示例 <sup>，实际 x2，独立结束标签 </u>。');
    expect(content.querySelector('sup')).toHaveTextContent('2');
    expect(content.querySelector('[class*="underline"]')).toHaveTextContent('跨行');
    expect(content).toHaveTextContent('示例 <sub>，代码 </sub>， 备注。');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it.each([
    ['multiline inline code', '代码 ``first\n<!-- 保留代码注释 -->\n<sup> {value}``。', '<!-- 保留代码注释 -->'],
    ['quoted fenced code', '> ```html\n> <!-- 保留代码注释 -->\n> <sup> {value}\n> ```', '<!-- 保留代码注释 -->'],
    ['indented code', '    <!-- 保留代码注释 -->\n    <sup> {value}', '<!-- 保留代码注释 -->'],
    ['tilde fence containing backticks', '~~~html\n```nested\n<!-- 保留代码注释 -->\n<sup> {value}\n~~~', '<!-- 保留代码注释 -->'],
    ['escaped comment', '文字 \\<!-- 保留字面注释 -->', '<!-- 保留字面注释 -->'],
    ['unmatched backtick', '未配对 ` 字符后还有 {"value":1} 和 <sup>。', '{"value":1} 和 <sup>'],
  ])('preserves literal content in %s', async (_kind, markdown, expected) => {
    const onSave = vi.fn();
    const { container } = render(<MarkdownArtifactEditor markdown={markdown} sourceRevision={1} onSave={onSave} />);
    await waitFor(() => expect(container.querySelector('.mdxeditor-root-contenteditable')).toHaveTextContent(expected));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(onSave).not.toHaveBeenCalled();
  });

  it.each([
    ['quoted block', '> $$\n> \\frac{1}{n}\n> $$', '\\frac{1}{n}'],
    ['list block', '- 公式\n\n  $$\n  \\frac{1}{n}\n  $$', '\\frac{1}{n}'],
    ['multiline inline', '公式 $\\frac{1}\n{n}$。', '\\frac{1}\n{n}'],
    ['comparison', '公式 $y_{<t}$。', 'y_{<t}'],
  ])('passes %s math unchanged to the formula renderer', (_kind, markdown, expected) => {
    const { container } = render(<MarkdownArtifactEditor markdown={markdown} sourceRevision={1} onSave={vi.fn()} />);
    expect(container.querySelector('annotation[encoding="application/x-tex"]')?.textContent).toBe(expected);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });
});
