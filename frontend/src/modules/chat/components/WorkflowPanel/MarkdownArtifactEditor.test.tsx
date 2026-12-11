import { renderMarkdownInEditMode } from '@/test/markdownEditMode';
vi.mock('./writerListNumberingPlugin', () => ({ writerListNumberingPlugin: () => ({}) }));
vi.mock('./writerImageDownloadPlugin', () => ({ writerImageDownloadPlugin: () => ({}) }));
vi.mock('./writerLocalSourcePlugin', () => ({ writerLocalSourcePlugin: () => ({}), writerLocalCodeEditor: {} }));
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const mdxMocks = vi.hoisted(() => ({
  rejectImport: false,
  onChange: undefined as ((value: string, initial?: boolean) => void) | undefined,
  imagePreviewHandler: undefined as ((url: string) => Promise<string>) | undefined,
}));

vi.mock('./writerEmptyHeadingPlugin', () => ({ writerEmptyHeadingPlugin: () => ({}) }));

vi.mock('@mdxeditor/editor', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@mdxeditor/editor')>();
  const React = await import('react');
  const { flushSync } = await import('react-dom');
  const emptyPlugin = () => ({});
  const EmptyControl = () => null;
  const FormattingControl = () => <button type='button' title='format-bold'>B</button>;
  const MDXEditor = React.forwardRef((props: Record<string, unknown>, ref) => {
    const markdownRef = React.useRef(String(props.markdown ?? ''));
    const surfaceRef = React.useRef<HTMLDivElement>(null);
    const [renderedMarkdown, setRenderedMarkdown] = React.useState(markdownRef.current);
    React.useImperativeHandle(ref, () => ({
      getMarkdown: () => markdownRef.current,
      setMarkdown: (markdown: string) => {
        markdownRef.current = markdown;
        if (surfaceRef.current) {
          surfaceRef.current.dataset.markdown = markdown;
          surfaceRef.current.scrollTop = 0;
        }
        const update = () => setRenderedMarkdown(markdown);
        if (globalThis.getSelection()?.rangeCount) flushSync(update);
        else update();
      },
    }));
    mdxMocks.onChange = props.onChange as typeof mdxMocks.onChange;
    const plugins = props.plugins as Array<{ toolbarContents?: () => React.ReactNode }>;
    const toolbar = plugins.find((plugin) => plugin.toolbarContents)?.toolbarContents?.();
    const hasInternalReference = renderedMarkdown.includes('[beta](#block-sec-1)');
    const hasSourceReference = renderedMarkdown.includes('[1](#source-4.1)');
    React.useEffect(() => {
      if (mdxMocks.rejectImport) {
        (props.onError as ((payload: { error: string; source: string }) => void) | undefined)?.({
          error: 'MDX parse error',
          source: renderedMarkdown,
        });
      }
    }, [props.onError, renderedMarkdown]);
    return (
      <div
        className={String(props.className ?? '')}
        data-markdown={renderedMarkdown}
        ref={surfaceRef}
      >
        <div className='mdxeditor-toolbar'>{toolbar}</div>
        <div className='mdxeditor-root-contenteditable'>
          <div
            contentEditable={!props.readOnly}
            data-testid='markdown-editable'
            suppressContentEditableWarning
            onInput={(event) => {
              const nextMarkdown = event.currentTarget.textContent ?? '';
              markdownRef.current = nextMarkdown;
              (props.onChange as ((markdown: string) => void) | undefined)?.(nextMarkdown);
            }}
          >
            <p>
              {'Alpha '}
              {hasInternalReference ? <a href='#block-sec-1'>beta</a> : 'beta'}
              {' gamma'}
            </p>
            <a href='https://example.com'>External link</a>
            {hasSourceReference && <a href='#source-4.1'>1</a>}
            <span id='block-sec-1'>Target</span>
          </div>
        </div>
      </div>
    );
  });
  return {
    ...actual,
    BlockTypeSelect: EmptyControl,
    BoldItalicUnderlineToggles: FormattingControl,
    ListsToggle: EmptyControl,
    MDXEditor,
    GenericJsxEditor: EmptyControl,
    codeBlockPlugin: emptyPlugin,
    codeMirrorPlugin: emptyPlugin,
    frontmatterPlugin: emptyPlugin,
    headingsPlugin: emptyPlugin,
    imagePlugin: ({
      imagePreviewHandler,
    }: {
      imagePreviewHandler: (url: string) => Promise<string>;
    }) => {
      mdxMocks.imagePreviewHandler = imagePreviewHandler;
      return {};
    },
    jsxPlugin: emptyPlugin,
    linkDialogPlugin: emptyPlugin,
    linkPlugin: emptyPlugin,
    listsPlugin: emptyPlugin,
    markdownShortcutPlugin: emptyPlugin,
    quotePlugin: emptyPlugin,
    tablePlugin: emptyPlugin,
    thematicBreakPlugin: emptyPlugin,
    toolbarPlugin: ({ toolbarContents }: { toolbarContents: () => React.ReactNode }) => ({
      toolbarContents,
    }),
  };
});

vi.mock('@ant-design/icons', () => ({
  CommentOutlined: () => null,
  DisconnectOutlined: () => null,
  DownOutlined: () => null,
  FileTextOutlined: () => null,
  FontSizeOutlined: () => null,
  HighlightOutlined: () => null,
  LinkOutlined: () => null,
  MenuFoldOutlined: () => null,
  MenuUnfoldOutlined: () => null,
  MoreOutlined: () => null,
  PictureOutlined: () => null,
}));

vi.mock('antd', async (importOriginal) => ({
  Popover: (await importOriginal<typeof import('antd')>()).Popover,
  Segmented: () => null,
  Space: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  Button: ({ children, disabled, loading, onClick }: { children: React.ReactNode; disabled?: boolean; loading?: boolean; onClick?: () => void }) => <button disabled={disabled || loading} onClick={onClick}>{children}</button>,
  Alert: ({ message }: { message: React.ReactNode }) => <div role='alert'>{message}</div>,
  Dropdown: ({
    children,
    menu,
    open,
    onOpenChange,
  }: {
    children: React.ReactNode;
    menu?: {
      items?: Array<{ key: string; label: React.ReactNode }>;
      onClick?: (info: { key: string }) => void;
    };
    open?: boolean;
    onOpenChange?: (open: boolean) => void;
  }) => (
    <div data-testid='reference-dropdown' onClick={() => onOpenChange?.(!open)}>
      {children}
      {open && (
        <div className='writer-markdown-editor__reference-dropdown' role='menu'>
          {menu?.items?.map((item) => (
            <button
              type='button'
              role='menuitem'
              key={item.key}
              onClick={(event) => {
                event.stopPropagation();
                menu.onClick?.({ key: item.key });
                onOpenChange?.(false);
              }}
            >
              {item.label}
            </button>
          ))}
        </div>
      )}
    </div>
  ),
}));

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => undefined },
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock('./ArtifactRewriteDialog', () => ({
  ArtifactRewriteInlineDiff: () => null,
  renderInlineDiff: (_oldText: string, newText: string) => newText,
}));

vi.mock('./ArtifactRewriteSelectionHighlight', () => ({
  ArtifactRewriteSelectionHighlight: ({ active }: { active: boolean }) => (
    <div data-testid='rewrite-selection-highlight' data-active={String(active)} />
  ),
}));

import { MarkdownArtifactEditor } from './MarkdownArtifactEditor';
import { SlotEditingContext } from './slotEditingContext';

function rect(): DOMRect {
  return {
    top: 100,
    right: 220,
    bottom: 120,
    left: 100,
    width: 120,
    height: 20,
    x: 100,
    y: 100,
    toJSON: () => ({}),
  } as DOMRect;
}

const rangeBoundingRectDescriptor = Object.getOwnPropertyDescriptor(
  window.Range.prototype,
  'getBoundingClientRect',
);
const rangeClientRectsDescriptor = Object.getOwnPropertyDescriptor(
  window.Range.prototype,
  'getClientRects',
);

beforeEach(() => {
  mdxMocks.rejectImport = false;
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    disconnect() {}
  });
  mdxMocks.imagePreviewHandler = undefined;
  Object.defineProperty(window.Range.prototype, 'getBoundingClientRect', {
    configurable: true,
    value: () => rect(),
  });
  Object.defineProperty(window.Range.prototype, 'getClientRects', {
    configurable: true,
    value: () => [rect()],
  });
});

function Harness() {
  const [rewriteOpen, setRewriteOpen] = useState(false);
  return (
    <>
      <button type='button' onClick={() => setRewriteOpen(false)}>close rewrite</button>
      <MarkdownArtifactEditor
        markdown={'Alpha [beta](#block-sec-1) gamma\n\n<a id="block-sec-1"></a>\n## 1 Target'}
        sourceRevision={1}
        onSave={async () => 1}
        onRewriteSelection={() => setRewriteOpen(true)}
        rewriteDialogOpen={rewriteOpen}
      />
    </>
  );
}

function ReferenceHarness({ onSave }: { onSave: (markdown: string, revision: number) => Promise<number> }) {
  const [source, setSource] = useState({
    markdown: '**Alpha** [beta](#block-sec-1) gamma\n\n<a id="block-sec-1"></a>\n## 1 Target',
    revision: 7,
  });
  return (
    <MarkdownArtifactEditor
      markdown={source.markdown}
      sourceRevision={source.revision}
      onSave={async (markdown, revision) => {
        const savedRevision = await onSave(markdown, revision);
        setSource({ markdown, revision: savedRevision });
        return savedRevision;
      }}
    />
  );
}

function ImageReferenceHarness({
  onSave,
}: {
  onSave: (markdown: string, revision: number) => Promise<number>;
}) {
  return (
    <MarkdownArtifactEditor
      markdown={[
        'Alpha beta gamma',
        '',
        '<a id="block-image-1"></a>',
        '![图1 雨后山间溪流图](https://example.com/rain.png)',
      ].join('\n')}
      sourceRevision={11}
      onSave={onSave}
    />
  );
}

function BackendUpdateHarness() {
  const [source, setSource] = useState({ markdown: 'Initial draft', revision: 7 });
  return (
    <>
      <button
        type='button'
        onClick={() => setSource({ markdown: 'Backend replacement', revision: 8 })}
      >
        update backend
      </button>
      <MarkdownArtifactEditor
        markdown={source.markdown}
        sourceRevision={source.revision}
        onSave={async () => source.revision}
      />
    </>
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  window.getSelection()?.removeAllRanges();
  vi.restoreAllMocks();
  if (rangeBoundingRectDescriptor) {
    Object.defineProperty(
      window.Range.prototype,
      'getBoundingClientRect',
      rangeBoundingRectDescriptor,
    );
  } else {
    Reflect.deleteProperty(window.Range.prototype, 'getBoundingClientRect');
  }
  if (rangeClientRectsDescriptor) {
    Object.defineProperty(window.Range.prototype, 'getClientRects', rangeClientRectsDescriptor);
  } else {
    Reflect.deleteProperty(window.Range.prototype, 'getClientRects');
  }
});

describe('MarkdownArtifactEditor MDX compatibility', () => {
  it('shows shared figure numbering without changing canonical image alt', async () => {
    const props = {
      markdown: '<a id="block-chart-001"></a>\n![比较](/static-files/paper-charts/test.svg)',
      sourceRevision: 1,
      onSave: vi.fn(async () => 2),
    };
    const { rerender } = render(<MarkdownArtifactEditor {...props}
      numbering={{ entries: { 'chart-001': { label: '图1' } } }} />);
    const block = document.createElement('div');
    block.dataset.editorBlockType = 'image';
    const image = document.createElement('img');
    image.alt = '比较';
    block.append(image);
    screen.getByTestId('markdown-editable').append(block);
    await waitFor(() => expect(block.dataset.writerImageCaption).toBe('图1 比较'));
    expect(image.alt).toBe('比较');
    expect(image.id).toBe('block-chart-001');
    rerender(<MarkdownArtifactEditor {...props}
      numbering={{ entries: { 'chart-001': { label: '图2' } } }} />);
    await waitFor(() => expect(block.dataset.writerImageCaption).toBe('图2 比较'));
    expect(image.alt).toBe('比较');
    expect(props.onSave).not.toHaveBeenCalled();
  });

  it('provides a labeled numbering button only for editable unordered headings', async () => {
    const props = {
      markdown: '<a id="block-sec-1"></a>\n## Heading',
      sourceRevision: 1,
      onSave: async () => 1,
    };
    const unordered = {
      ordered_style: 'hierarchical' as const,
      entries: { 'sec-1': { mode: 'unordered' as const, label: '' } },
    };
    const { rerender } = renderMarkdownInEditMode(<MarkdownArtifactEditor {...props} numbering={unordered} />);
    const heading = document.createElement('h2');
    heading.textContent = 'Heading';
    screen.getByTestId('markdown-editable').append(heading);

    const control = await screen.findByRole('button', { name: 'chat.writerIR.numberingSettings' });
    expect(screen.getByTestId('markdown-editable')).not.toContainElement(control);
    expect(control).toHaveAttribute('aria-haspopup', 'dialog');
    expect(control).toHaveAttribute('data-writer-numbering-control', 'block-sec-1');
    expect(heading.textContent).toBe('Heading');

    rerender(<MarkdownArtifactEditor {...props} numbering={unordered} readOnly />);
    await waitFor(() => expect(control).not.toBeInTheDocument());
    rerender(<MarkdownArtifactEditor {...props} numbering={unordered} />);
    fireEvent.click(screen.getByRole('button', { name: 'chat.slots.editText' }));
    await screen.findByRole('button', { name: 'chat.writerIR.numberingSettings' });
    rerender(<MarkdownArtifactEditor {...props} numbering={{
      ...unordered,
      entries: { 'sec-1': { mode: 'ordered', label: '1' } },
    }} />);
    await waitFor(() => expect(screen.queryByRole('button', {
      name: 'chat.writerIR.numberingSettings',
    })).not.toBeInTheDocument());
  });

  it.each([12, 40])('keeps the unordered heading control connected to the heading across a %spx gutter', async (gutter) => {
    renderMarkdownInEditMode(<MarkdownArtifactEditor markdown={'<a id="block-sec-1"></a>\n## Heading'}
      sourceRevision={1} onSave={async () => 1}
      numbering={{ ordered_style: 'hierarchical', entries: { 'sec-1': { mode: 'unordered', label: '' } } }} />);
    const surface = document.querySelector<HTMLElement>('.writer-markdown-editor__surface')!;
    vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({ ...rect(), left: 100, width: 400 });
    const heading = document.createElement('h2');
    heading.textContent = 'Heading';
    vi.spyOn(heading, 'getBoundingClientRect').mockReturnValue({ ...rect(), left: 100 + gutter });
    screen.getByTestId('markdown-editable').append(heading);
    const control = await screen.findByRole('button', { name: 'chat.writerIR.numberingSettings' });
    // Moving straight from the heading into the control must not cross a dead zone
    // which hides the button before the pointer can reach it.
    expect(parseFloat(control.style.left) + parseFloat(control.style.width)).toBe(gutter);
    fireEvent.mouseOver(heading);
    fireEvent.mouseOut(heading, { relatedTarget: control });
    fireEvent.mouseOver(control, { relatedTarget: heading });
    expect(control).toHaveAttribute('data-visible', 'true');
    fireEvent.click(control);
    expect(control).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByRole('dialog', { name: 'chat.writerIR.numberingSettings' })).toBeInTheDocument();
  });

  it('shows the level on empty headings and removes the hint when text is entered', async () => {
    renderMarkdownInEditMode(<MarkdownArtifactEditor markdown='# Title' sourceRevision={1} onSave={async () => 1} />);
    const editable = screen.getByTestId('markdown-editable');
    const heading = document.createElement('h2');
    heading.innerHTML = '<br><button data-writer-outline-control="sec-1" contenteditable="false">Instructions</button>';
    editable.append(heading);

    await waitFor(() => expect(heading).toHaveAttribute('data-writer-heading-placeholder', 'chat.writerMarkdown.headingPlaceholders.h2'));
    const text = document.createTextNode(' ');
    heading.prepend(text);
    text.data = 'New heading';
    await waitFor(() => expect(heading).not.toHaveAttribute('data-writer-heading-placeholder'));
    text.data = '';
    await waitFor(() => expect(heading).toHaveAttribute('data-writer-heading-placeholder', 'chat.writerMarkdown.headingPlaceholders.h2'));
  });

  it('keeps the empty-heading control visible above the heading in a compact gutter', async () => {
    const { container } = renderMarkdownInEditMode(<MarkdownArtifactEditor markdown='# Title' sourceRevision={1} onSave={async () => 1} />);
    const editable = screen.getByTestId('markdown-editable');
    const heading = document.createElement('h2');
    heading.innerHTML = '<br>';
    editable.append(heading);
    const surface = container.querySelector<HTMLElement>('.writer-markdown-editor__surface')!;
    vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({ ...rect(), width: 300, right: 400 });
    vi.spyOn(heading, 'getBoundingClientRect').mockReturnValue({ ...rect(), left: 122, top: 200 });
    const range = document.createRange();
    range.selectNodeContents(heading);
    range.collapse(true);
    window.getSelection()?.addRange(range);
    fireEvent.mouseUp(heading);

    const root = container.querySelector<HTMLElement>('.writer-markdown-editor')!;
    await waitFor(() => expect(root).toHaveClass('writer-markdown-editor--empty-heading-toolbar'));
    const left = parseFloat(root.style.getPropertyValue('--writer-markdown-selection-toolbar-left'));
    const top = parseFloat(root.style.getPropertyValue('--writer-markdown-selection-toolbar-top'));
    expect(left).toBeGreaterThanOrEqual(0);
    expect(left + 56).toBeLessThanOrEqual(300);
    expect(top).toBeGreaterThanOrEqual(0);
    expect(top + 26).toBeLessThanOrEqual(100);
  });

  it('renders PDF text without passing HTML page comments to the MDX parser', () => {
    const { container } = render(
      <MarkdownArtifactEditor
        markdown={'<!-- 第 1 页 -->\n\n招标文件正文'}
        sourceRevision={1}
        onSave={async () => 1}
      />,
    );

    expect(
      container.querySelector<HTMLElement>('.writer-markdown-editor__surface')?.dataset.markdown,
    ).toBe('<a id="writer-page-marker-1" />\n\n招标文件正文');
  });

  it('shows the original text when the MDX parser rejects a document', async () => {
    mdxMocks.rejectImport = true;
    render(
      <MarkdownArtifactEditor
        markdown={'<!-- unsupported -->\n\n正文仍需可见'}
        sourceRevision={1}
        onSave={async () => 1}
      />,
    );

    const fallback = await screen.findByRole('alert');
    expect(fallback).toHaveTextContent('chat.writerMarkdown.renderFallback');
    expect(fallback).toHaveTextContent('正文仍需可见');
  });

  it('renders outline controls only when the document has a heading', () => {
    const withoutHeading = render(
      <MarkdownArtifactEditor
        markdown='正文内容'
        sourceRevision={1}
        onSave={async () => 1}
      />,
    );

    expect(withoutHeading.container.querySelector('.writer-markdown-editor'))
      .toHaveClass('writer-markdown-editor--no-outline');
    expect(
      screen.queryByRole('button', { name: 'chat.writerIR.expandOutline' }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText('chat.writerIR.noHeadings')).not.toBeInTheDocument();

    withoutHeading.unmount();
    render(
      <MarkdownArtifactEditor
        markdown='# 文档标题'
        sourceRevision={1}
        onSave={async () => 1}
      />,
    );

    const expand = screen.getByRole('button', { name: 'chat.writerIR.expandOutline' });
    const outline = document.getElementById(expand.getAttribute('aria-controls')!)!;
    expect(outline).not.toBeVisible();
    fireEvent.click(expand);
    expect(outline).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'chat.writerIR.collapseOutline' }));
    expect(outline).not.toBeVisible();
    expect(screen.getByRole('button', { name: 'chat.writerIR.expandOutline' })).toBeVisible();
  });

  it('renders plain-text JSON braces without changing inline or fenced code', () => {
    const markdown = [
      '配图：{"reference_image_index": 0}',
      '',
      '行内代码：`{"keep": true}`',
      '',
      '```json',
      '{"keep": true}',
      '```',
    ].join('\n');

    const { container } = render(
      <MarkdownArtifactEditor
        markdown={markdown}
        sourceRevision={1}
        onSave={async () => 1}
      />,
    );

    expect(
      container.querySelector<HTMLElement>('.writer-markdown-editor__surface')?.dataset.markdown,
    ).toBe([
      '配图：\\{"reference_image_index": 0\\}',
      '',
      '行内代码：`{"keep": true}`',
      '',
      '```json',
      '{"keep": true}',
      '```',
    ].join('\n'));
  });

  it.each([
    '![人物关系图](<_assets/ac/image.jpg>)',
    '![人物[关系]图](<_assets/ac/image.jpg> "人物关系")',
    '![图]( <_assets/人物 关系{1}.jpg> )',
    '![图](</Users/example/Application Support/LazyMind/image.jpg>)',
    '![图](<https://example.com/image.jpg>)',
    '[查看原图](<_assets/ac/image.jpg>)',
  ])('preserves bracketed Markdown destinations: %s', (markdown) => {
    const { container } = render(
      <MarkdownArtifactEditor markdown={markdown} sourceRevision={1} onSave={async () => 1} />,
    );

    expect(container.querySelector<HTMLElement>('.writer-markdown-editor__surface')?.dataset.markdown)
      .toBe(markdown);
  });

  it('still escapes angle brackets in plain text and incomplete image destinations', () => {
    const markdown = '普通文本 <_assets/image.jpg>\n\n![图](<_assets/image.jpg>';
    const { container } = render(
      <MarkdownArtifactEditor markdown={markdown} sourceRevision={1} onSave={async () => 1} />,
    );

    expect(container.querySelector<HTMLElement>('.writer-markdown-editor__surface')?.dataset.markdown)
      .toBe('普通文本 \\<_assets/image.jpg>\n\n![图](\\<_assets/image.jpg>');
  });
});

describe('MarkdownArtifactEditor rewrite selection highlight', () => {
  it('uses the image resolver supplied by the writer document response', async () => {
    const resolveImageUrl = vi.fn(async (url: string) => `/preview/${url}`);
    render(
      <MarkdownArtifactEditor
        markdown='![diagram](docs/assets/diagram.png)'
        resolveImageUrl={resolveImageUrl}
        sourceRevision={1}
        onSave={async () => 1}
      />,
    );

    expect(mdxMocks.imagePreviewHandler).toBe(resolveImageUrl);
    await expect(mdxMocks.imagePreviewHandler?.('docs/assets/diagram.png'))
      .resolves.toBe('/preview/docs/assets/diagram.png');
  });

  it('renders numbering from state in the outline without changing the heading title', () => {
    render(
      <MarkdownArtifactEditor
        markdown={'# Document\n\n<a id="block-section-1"></a>\n## Heading'}
        numbering={{
          ordered_style: 'hierarchical',
          entries: { 'section-1': { label: '1.' } },
        }}
        sourceRevision={1}
        onSave={async () => 1}
      />,
    );

    fireEvent.click(screen.getByLabelText('chat.writerIR.expandOutline'));

    const link = screen.getByTitle('1. Heading');
    expect(link).toHaveTextContent('1.Heading');
    expect(link.querySelector('.writer-markdown-editor__outline-number'))
      .toHaveTextContent('1.');
  });

  it('passes TeX expressions unchanged to the formula plugin', () => {
    const { container } = render(
      <MarkdownArtifactEditor
        markdown={'$\\mathcal{D}=\\{(x_i,y_i)\\}_{i=1}^{N}$ and $y_{<t}$'}
        sourceRevision={1}
        onSave={async () => 1}
      />,
    );
    expect(container.querySelector<HTMLElement>('.writer-markdown-editor__surface')?.dataset.markdown)
      .toBe('$\\mathcal{D}=\\{(x_i,y_i)\\}_{i=1}^{N}$ and $y_{<t}$');
  });

  it.each(['editor', 'artifact', 'tab', 'composite'])('navigates the outline using the actual %s scroller', (owner) => {
    const { container } = render(
      <div className='workflow-panel__tab-content' style={{ overflowY: 'auto' }}>
        <div className='composite-grid' style={{ overflowY: 'auto' }}>
          <div className='workflow-slot__artifact-body' style={{ overflowY: 'auto' }}>
            <MarkdownArtifactEditor
              markdown={'# Document\n\n<a id="block-sec-1"></a>\n## Heading'}
              sourceRevision={1}
              onSave={async () => 1}
            />
          </div>
        </div>
      </div>,
    );
    const surface = container.querySelector<HTMLElement>('.writer-markdown-editor__surface')!;
    surface.style.overflowY = owner === 'editor' ? 'auto' : 'visible';
    const selectors = {
      editor: '.writer-markdown-editor__surface',
      artifact: '.workflow-slot__artifact-body',
      tab: '.workflow-panel__tab-content',
      composite: '.composite-grid',
    };
    const scroller = container.querySelector<HTMLElement>(selectors[owner as keyof typeof selectors])!;
    Object.defineProperties(scroller, {
      clientHeight: { value: 300 },
      scrollHeight: { value: 1800 },
      clientTop: { value: 1 },
    });
    scroller.scrollTop = 100;
    vi.spyOn(scroller, 'getBoundingClientRect').mockReturnValue({ top: 200 } as DOMRect);
    const target = container.querySelector<HTMLElement>('#block-sec-1')!;
    vi.spyOn(target, 'getBoundingClientRect').mockReturnValue({ top: 900 } as DOMRect);
    const scrollTo = vi.fn();
    Object.defineProperty(scroller, 'scrollTo', { value: scrollTo });
    // A clipping ancestor must not intercept navigation, even if it overflows.
    const root = container.querySelector<HTMLElement>('.writer-markdown-editor')!;
    root.style.overflowY = 'hidden';
    Object.defineProperties(root, {
      clientHeight: { value: 300 },
      scrollHeight: { value: 1800 },
    });
    const clippedScrollTo = vi.fn();
    Object.defineProperty(root, 'scrollTo', { value: clippedScrollTo });

    fireEvent.click(screen.getByLabelText('chat.writerIR.expandOutline'));
    fireEvent.click(screen.getByTitle('Heading'));

    expect(scrollTo).toHaveBeenCalledWith({ top: 791, behavior: 'smooth' });
    expect(clippedScrollTo).not.toHaveBeenCalled();
  });

  it('navigates internal references without opening the link editor', () => {
    const { container } = render(<Harness />);
    const surface = container.querySelector<HTMLElement>('.writer-markdown-editor__surface');
    const editableRoot = container.querySelector<HTMLElement>('.mdxeditor-root-contenteditable');
    const internalLink = container.querySelector<HTMLAnchorElement>('a[href^="#block-"]');
    const externalLink = container.querySelector<HTMLAnchorElement>('a[href^="https://"]');
    const linkEditorClick = vi.fn();
    const linkEditorMouseDown = vi.fn();
    const scrollTo = vi.fn();

    expect(surface).not.toBeNull();
    expect(editableRoot).not.toBeNull();
    expect(internalLink).not.toBeNull();
    expect(externalLink).not.toBeNull();
    Object.defineProperty(surface!, 'scrollTo', { value: scrollTo });
    surface!.style.overflowY = 'auto';
    Object.defineProperties(surface!, {
      clientHeight: { value: 300 },
      scrollHeight: { value: 1200 },
    });
    editableRoot!.addEventListener('click', (event) => {
      event.preventDefault();
      linkEditorClick();
    });
    editableRoot!.addEventListener('mousedown', linkEditorMouseDown);

    const internalMouseDown = new MouseEvent('mousedown', { bubbles: true, cancelable: true });
    internalLink!.dispatchEvent(internalMouseDown);

    expect(internalMouseDown.defaultPrevented).toBe(true);
    expect(linkEditorMouseDown).not.toHaveBeenCalled();

    const internalClick = new MouseEvent('click', { bubbles: true, cancelable: true });
    internalLink!.dispatchEvent(internalClick);

    expect(internalClick.defaultPrevented).toBe(true);
    expect(linkEditorClick).not.toHaveBeenCalled();
    expect(scrollTo).toHaveBeenCalledTimes(1);

    externalLink!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }));
    externalLink!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
    expect(linkEditorMouseDown).toHaveBeenCalledTimes(1);
    expect(linkEditorClick).toHaveBeenCalledTimes(1);
  });

  it('renders chat source references as non-editable badges and opens their source', () => {
    const onOpenSourceReference = vi.fn();
    const { container } = render(
      <MarkdownArtifactEditor
        markdown='Evidence [1](#source-4.1)'
        sourceRevision={1}
        presentation='chat'
        onSave={async () => 1}
        onOpenSourceReference={onOpenSourceReference}
        sourceReferences={[{
          citationId: '4.1',
          faviconUrl: 'https://www.google.com/s2/favicons?domain=docs.python.org&sz=64',
          href: 'https://docs.python.org/3/',
          label: 'Python documentation',
          title: 'Python documentation',
        }]}
      />,
    );
    const editableRoot = container.querySelector<HTMLElement>('.mdxeditor-root-contenteditable');
    const sourceLink = container.querySelector<HTMLAnchorElement>('a[href="#source-4.1"]');
    const linkEditorClick = vi.fn();

    expect(editableRoot).not.toBeNull();
    expect(sourceLink).not.toBeNull();
    expect(sourceLink).toHaveAttribute('data-writer-source-citation', 'true');
    expect(sourceLink).toHaveAttribute('contenteditable', 'false');
    expect(sourceLink).toHaveAttribute('role', 'button');
    expect(sourceLink).toHaveAttribute('tabindex', '0');
    expect(sourceLink).toHaveAttribute('data-writer-source-label', 'Python documentation');
    expect(sourceLink).not.toHaveAttribute('data-writer-source-initial');
    expect(sourceLink).not.toHaveAttribute('data-writer-source-has-icon');
    expect(sourceLink).toHaveAttribute('aria-label', 'chat.references Python documentation');
    expect(sourceLink).not.toHaveAttribute('title');
    expect(sourceLink?.style.getPropertyValue('--writer-source-icon')).toBe('');
    editableRoot!.addEventListener('click', linkEditorClick);

    fireEvent.mouseOver(sourceLink!);
    expect(screen.getByRole('tooltip')).toHaveTextContent('Python documentation');
    expect(screen.getByRole('tooltip')).toHaveTextContent('https://docs.python.org/3/');

    fireEvent.mouseOut(sourceLink!, { relatedTarget: editableRoot });
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();

    const click = new MouseEvent('click', { bubbles: true, cancelable: true });
    sourceLink!.dispatchEvent(click);

    expect(click.defaultPrevented).toBe(true);
    expect(linkEditorClick).not.toHaveBeenCalled();
    expect(onOpenSourceReference).toHaveBeenCalledWith('4.1');

    fireEvent.keyDown(sourceLink!, { key: 'Enter' });
    expect(onOpenSourceReference).toHaveBeenCalledTimes(2);
  });

  it('keeps the selection highlighted while AI polish is open and clears it on close', async () => {
    const { container } = renderMarkdownInEditMode(<Harness />);
    const paragraph = container.querySelector('p');
    const textNode = paragraph?.firstChild;
    expect(paragraph).not.toBeNull();
    expect(textNode).not.toBeNull();

    const range = document.createRange();
    range.setStart(textNode!, 0);
    range.setEnd(textNode!, 5);
    Object.defineProperty(range, 'getBoundingClientRect', { value: () => rect() });
    Object.defineProperty(range, 'getClientRects', { value: () => [rect()] });
    const browserSelection = window.getSelection();
    browserSelection?.removeAllRanges();
    browserSelection?.addRange(range);
    fireEvent.mouseUp(paragraph!);

    const polish = await screen.findByTitle('chat.artifactRewrite.action');
    expect((polish as HTMLButtonElement).disabled).toBe(false);
    polish.focus();
    browserSelection?.removeAllRanges();
    document.dispatchEvent(new Event('selectionchange'));
    expect((polish as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(polish);

    await waitFor(() => {
      expect(screen.getByTestId('rewrite-selection-highlight').getAttribute('data-active')).toBe('true');
    });

    fireEvent.click(screen.getByRole('button', { name: 'close rewrite' }));
    await waitFor(() => {
      expect(screen.getByTestId('rewrite-selection-highlight').getAttribute('data-active')).toBe('false');
    });
  });

  it('keeps the editor selection state during toolbar mousedown', async () => {
    const { container } = renderMarkdownInEditMode(<Harness />);
    const paragraph = container.querySelector('p');
    const textNode = paragraph?.firstChild;
    expect(paragraph).not.toBeNull();
    expect(textNode).not.toBeNull();

    const range = document.createRange();
    range.setStart(textNode!, 0);
    range.setEnd(textNode!, 5);
    const browserSelection = window.getSelection();
    browserSelection?.removeAllRanges();
    browserSelection?.addRange(range);
    fireEvent.mouseUp(paragraph!);

    const polish = await screen.findByTitle('chat.artifactRewrite.action');
    const bold = await screen.findByTitle('format-bold');
    expect((polish as HTMLButtonElement).disabled).toBe(false);

    fireEvent.mouseDown(bold);
    browserSelection?.removeAllRanges();
    document.dispatchEvent(new Event('selectionchange'));

    expect((polish as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(bold);
  });

  it('positions the selection toolbar in the scrollable editor surface', async () => {
    const { container } = renderMarkdownInEditMode(<Harness />);
    const editor = container.querySelector<HTMLElement>('.writer-markdown-editor');
    const surface = container.querySelector<HTMLElement>('.writer-markdown-editor__surface');
    const toolbar = container.querySelector<HTMLElement>('.mdxeditor-toolbar');
    const paragraph = container.querySelector('p');
    const textNode = paragraph?.firstChild;
    expect(editor).not.toBeNull();
    expect(surface).not.toBeNull();
    expect(toolbar).not.toBeNull();
    expect(textNode).not.toBeNull();

    vi.spyOn(surface!, 'getBoundingClientRect').mockReturnValue({
      ...rect(),
      top: 80,
      right: 800,
      bottom: 500,
      left: 300,
      width: 500,
      height: 420,
    });
    Object.defineProperty(surface!, 'clientTop', { configurable: true, value: 3 });
    Object.defineProperty(surface!, 'clientLeft', { configurable: true, value: 2 });
    Object.defineProperty(surface!, 'scrollTop', { configurable: true, value: 20 });
    Object.defineProperty(surface!, 'scrollLeft', { configurable: true, value: 5 });
    vi.spyOn(toolbar!, 'getBoundingClientRect').mockReturnValue({
      ...rect(),
      top: 0,
      right: 320,
      bottom: 42,
      left: 0,
      width: 320,
      height: 42,
    });

    const range = document.createRange();
    range.setStart(textNode!, 0);
    range.setEnd(textNode!, 5);
    const selectedRect = {
      ...rect(),
      top: 200,
      right: 740,
      bottom: 220,
      left: 620,
      width: 120,
      height: 20,
    };
    Object.defineProperty(range, 'getBoundingClientRect', { value: () => selectedRect });
    Object.defineProperty(range, 'getClientRects', { value: () => [selectedRect] });
    const browserSelection = window.getSelection();
    browserSelection?.removeAllRanges();
    browserSelection?.addRange(range);
    fireEvent.mouseUp(paragraph!);

    await waitFor(() => {
      expect(editor!.style.getPropertyValue('--writer-markdown-selection-toolbar-top'))
        .toBe('87px');
      expect(editor!.style.getPropertyValue('--writer-markdown-selection-toolbar-left'))
        .toBe('175px');
      expect(editor!.style.getPropertyValue('--writer-markdown-selection-toolbar-max-width'))
        .toBe('484px');
    });
  });

  it('offers the chat citation action inside the selection toolbar', async () => {
    const onCiteSelection = vi.fn();
    const { container } = renderMarkdownInEditMode(
      <MarkdownArtifactEditor
        markdown='Alpha beta gamma'
        sourceRevision={1}
        presentation='chat'
        onSave={async () => 1}
        onCiteSelection={onCiteSelection}
      />,
    );
    const paragraph = container.querySelector('p');
    const textNode = paragraph?.firstChild;
    expect(textNode).not.toBeNull();

    const range = document.createRange();
    range.setStart(textNode!, 0);
    range.setEnd(textNode!, 5);
    const browserSelection = window.getSelection();
    browserSelection?.removeAllRanges();
    browserSelection?.addRange(range);
    fireEvent.mouseUp(paragraph!);

    fireEvent.click(await screen.findByTitle('chat.cite'));
    expect(onCiteSelection).toHaveBeenCalledWith('Alpha');
  });

  it('selects a whole chat paragraph after hovering its leading gutter for one second', () => {
    vi.useFakeTimers();
    try {
      const { container } = renderMarkdownInEditMode(
        <MarkdownArtifactEditor
          markdown='Alpha beta gamma'
          sourceRevision={1}
          presentation='chat'
          onSave={async () => 1}
        />,
      );
      const editor = container.querySelector<HTMLElement>('.writer-markdown-editor');
      const editable = screen.getByTestId('markdown-editable');
      const paragraph = container.querySelector<HTMLElement>('p');
      expect(editor).not.toBeNull();
      expect(paragraph).not.toBeNull();
      vi.spyOn(editable, 'getBoundingClientRect').mockReturnValue({
        ...rect(),
        left: 80,
        right: 500,
        width: 420,
      });
      vi.spyOn(paragraph!, 'getBoundingClientRect').mockReturnValue({
        ...rect(),
        left: 100,
        right: 500,
        width: 400,
      });

      fireEvent.mouseMove(editor!, { clientX: 90, clientY: 110 });
      act(() => vi.advanceTimersByTime(999));
      expect(window.getSelection()?.toString()).toBe('');
      act(() => vi.advanceTimersByTime(1));
      expect(window.getSelection()?.toString()).toContain('Alpha beta gamma');
    } finally {
      vi.useRealTimers();
    }
  });

  it('updates cross-reference heading labels from independent numbering and preserves anchors', async () => {
    const markdown = 'Alpha beta gamma\n\n<a id="block-sec-1"></a>\n### Target section';
    const onSave = vi.fn(async (_markdown: string) => 2);
    const renderEditor = (label?: string) => (
      <MarkdownArtifactEditor
        markdown={markdown}
        sourceRevision={1}
        numbering={{ ordered_style: 'hierarchical', entries: label === undefined ? {} : { 'sec-1': { label } } }}
        onSave={onSave}
      />
    );
    const { container, rerender } = renderMarkdownInEditMode(renderEditor('1.1'));
    const paragraph = container.querySelector('p')!;
    const range = document.createRange();
    range.setStart(paragraph.firstChild!, 0);
    range.setEnd(paragraph.firstChild!, 5);
    Object.defineProperty(range, 'getBoundingClientRect', { value: () => rect() });
    Object.defineProperty(range, 'getClientRects', { value: () => [rect()] });
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
    fireEvent.mouseUp(paragraph);

    const trigger = await screen.findByTitle('chat.writerIR.crossReference');
    fireEvent.mouseDown(trigger);
    fireEvent.click(trigger);
    expect(screen.getByTitle('1.1 Target section')).toBeInTheDocument();

    rerender(renderEditor());
    expect(screen.getByTitle('Target section')).toBeInTheDocument();
    expect(screen.queryByTitle('1.1 Target section')).not.toBeInTheDocument();

    rerender(renderEditor('3.2'));
    fireEvent.click(screen.getByTitle('3.2 Target section'));
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1));
    expect(onSave.mock.calls[0][0]).toBe(markdown.replace('Alpha', '[Alpha](#block-sec-1)'));
  });

  it('reports the controlled reference dropdown expanded state', async () => {
    const { container } = renderMarkdownInEditMode(<Harness />);
    const paragraph = container.querySelector('p');
    const textNode = paragraph?.firstChild;
    expect(paragraph).not.toBeNull();
    expect(textNode).not.toBeNull();

    const range = document.createRange();
    range.setStart(textNode!, 0);
    range.setEnd(textNode!, 5);
    Object.defineProperty(range, 'getBoundingClientRect', { value: () => rect() });
    Object.defineProperty(range, 'getClientRects', { value: () => [rect()] });
    const browserSelection = window.getSelection();
    browserSelection?.removeAllRanges();
    browserSelection?.addRange(range);
    fireEvent.mouseUp(paragraph!);

    const referenceTrigger = await screen.findByTitle('chat.writerIR.crossReference');
    expect((referenceTrigger as HTMLButtonElement).disabled).toBe(false);
    expect(referenceTrigger.getAttribute('aria-expanded')).toBe('false');

    fireEvent.mouseDown(referenceTrigger);
    fireEvent.click(referenceTrigger);
    expect(referenceTrigger.getAttribute('aria-expanded')).toBe('true');

    fireEvent.click(referenceTrigger);
    expect(referenceTrigger.getAttribute('aria-expanded')).toBe('false');
  });

  it('keeps overflow actions available from the compact toolbar menu', async () => {
    const { container } = renderMarkdownInEditMode(<Harness />);
    const paragraph = container.querySelector('p');
    const textNode = paragraph?.firstChild;
    expect(textNode).not.toBeNull();

    const range = document.createRange();
    range.setStart(textNode!, 0);
    range.setEnd(textNode!, 5);
    const browserSelection = window.getSelection();
    browserSelection?.removeAllRanges();
    browserSelection?.addRange(range);
    fireEvent.mouseUp(paragraph!);

    const moreActions = await screen.findByTitle('chat.writerMarkdown.moreActions');
    expect(moreActions).toHaveAttribute('aria-expanded', 'false');
    fireEvent.mouseDown(moreActions);
    fireEvent.click(moreActions);
    expect(moreActions).toHaveAttribute('aria-expanded', 'true');
    const overflowMenu = screen.getByRole('menu', { hidden: true });
    expect(overflowMenu).toHaveTextContent('chat.artifactRewrite.action');
    expect(overflowMenu).toHaveTextContent('chat.writerIR.crossReference');
    expect(overflowMenu).toHaveTextContent('chat.writerIR.removeCrossReference');
  });

  it('applies and saves a cross-reference to an anchored image', async () => {
    const onSave = vi.fn(async () => 12);
    const { container } = renderMarkdownInEditMode(<ImageReferenceHarness onSave={onSave} />);
    const paragraph = container.querySelector('p');
    const textNode = paragraph?.firstChild;
    expect(paragraph).not.toBeNull();
    expect(textNode).not.toBeNull();

    const range = document.createRange();
    range.setStart(textNode!, 0);
    range.setEnd(textNode!, 5);
    const browserSelection = window.getSelection();
    browserSelection?.removeAllRanges();
    browserSelection?.addRange(range);
    fireEvent.mouseUp(paragraph!);

    const referenceTrigger = await screen.findByTitle('chat.writerIR.crossReference');
    fireEvent.mouseDown(referenceTrigger);
    fireEvent.click(referenceTrigger);
    fireEvent.click(screen.getByTitle('图1 雨后山间溪流图'));

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1));
    expect(onSave).toHaveBeenCalledWith(
      [
        '[Alpha](#block-image-1) beta gamma',
        '',
        '<a id="block-image-1"></a>',
        '![图1 雨后山间溪流图](https://example.com/rain.png)',
      ].join('\n'),
      11,
      'draft',
      undefined,
    );
  });

  it('removes an internal reference and saves the unchanged visible wording', async () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      callback(0);
      return 0;
    });
    const onSave = vi.fn(async () => 8);
    const { container } = renderMarkdownInEditMode(<ReferenceHarness onSave={onSave} />);
    const surface = container.querySelector<HTMLElement>('.writer-markdown-editor__surface');
    const reference = container.querySelector<HTMLAnchorElement>('p a[href="#block-sec-1"]');
    const textNode = reference?.firstChild;
    expect(surface).not.toBeNull();
    expect(reference).not.toBeNull();
    expect(textNode).not.toBeNull();
    surface!.scrollTop = 64;

    const range = document.createRange();
    range.setStart(textNode!, 0);
    range.setEnd(textNode!, 4);
    Object.defineProperty(range, 'getBoundingClientRect', { value: () => rect() });
    Object.defineProperty(range, 'getClientRects', { value: () => [rect()] });
    const browserSelection = window.getSelection();
    browserSelection?.removeAllRanges();
    browserSelection?.addRange(range);
    fireEvent.mouseUp(reference!);

    const scrollTo = vi.fn();
    Object.defineProperty(surface!, 'scrollTo', { value: scrollTo });
    fireEvent.click(reference!);
    expect(scrollTo).not.toHaveBeenCalled();

    const remove = await screen.findByTitle('chat.writerIR.removeCrossReference');
    expect((remove as HTMLButtonElement).disabled).toBe(false);
    expect((screen.getByTitle('chat.writerIR.crossReference') as HTMLButtonElement).disabled)
      .toBe(true);
    fireEvent.mouseDown(remove);
    fireEvent.click(remove);

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1));
    expect(onSave).toHaveBeenCalledWith(
      '**Alpha** beta gamma\n\n<a id="block-sec-1"></a>\n## 1 Target',
      7,
    );
    await waitFor(() => {
      const restoredSelection = window.getSelection();
      expect(restoredSelection?.toString()).toBe('beta');
      expect(container.contains(restoredSelection?.anchorNode ?? null)).toBe(true);
      expect(container.contains(restoredSelection?.focusNode ?? null)).toBe(true);
    });
    expect(container.querySelector('p a[href="#block-sec-1"]')).toBeNull();
    expect(surface!.scrollTop).toBe(64);
  });
});

describe('MarkdownArtifactEditor conflict refresh', () => {
  it('keeps the local draft when saving the refreshed revision conflicts again', async () => {
    const onSave = vi.fn().mockRejectedValue({ response: { status: 409 } });
    const onRefresh = vi.fn();
    const { rerender } = renderMarkdownInEditMode(
      <MarkdownArtifactEditor markdown='Original document' sourceRevision={1} onSave={onSave} onRefresh={onRefresh} />,
    );
    const editable = screen.getByTestId('markdown-editable');
    editable.textContent = 'My retained local draft';
    fireEvent.input(editable);
    rerender(<MarkdownArtifactEditor markdown='Remote version two' sourceRevision={2} onSave={onSave} onRefresh={onRefresh} />);
    fireEvent.click(screen.getByRole('button', { name: 'chat.writerMarkdown.saveLocalVersion' }));
    await screen.findByText('chat.writerMarkdown.revisionConflict');
    expect(editable).toHaveTextContent('My retained local draft');
    expect(onSave).toHaveBeenCalledWith('My retained local draft', 2, 'draft', undefined);
    expect(screen.queryByRole('button', { name: 'chat.writerMarkdown.useRemoteVersion' })).toBeNull();
    expect(screen.getByRole('button', { name: 'common.refresh' })).toBeEnabled();
  });

  it('recovers from a rejected autosave after refresh without silently discarding the draft', async () => {
    const onSave = vi.fn().mockRejectedValue({ response: { status: 409 } });
    const { rerender, container } = renderMarkdownInEditMode(
      <MarkdownArtifactEditor markdown='Original document' sourceRevision={1} onSave={onSave} onRefresh={refresh} />,
    );
    function refresh() {
      rerender(<MarkdownArtifactEditor markdown='Fresh server document' sourceRevision={2} onSave={onSave} onRefresh={refresh} />);
    }
    const editable = screen.getByTestId('markdown-editable');
    editable.textContent = 'Unsaved local document';
    fireEvent.input(editable);
    await screen.findByText('chat.writerMarkdown.revisionConflict', {}, { timeout: 2000 });
    expect(screen.queryByRole('button', { name: 'chat.writerMarkdown.useRemoteVersion' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'common.refresh' }));
    expect(editable).toHaveTextContent('Unsaved local document');
    fireEvent.click(screen.getByRole('button', { name: 'chat.writerMarkdown.useRemoteVersion' }));
    expect(container.querySelector('.writer-markdown-editor__surface')).toHaveAttribute('data-markdown', 'Fresh server document');
    expect(screen.queryByText('chat.writerMarkdown.revisionConflict')).toBeNull();
    expect(screen.queryByText('chat.writerMarkdown.externalUpdate')).toBeNull();
    expect(onSave).toHaveBeenCalledTimes(1);
  });

  it('refreshes the remote version while preserving local text until the user chooses it', async () => {
    const onSave = vi.fn();
    const onRefresh = vi.fn();
    const { rerender, container } = renderMarkdownInEditMode(
      <MarkdownArtifactEditor markdown='Original document' sourceRevision={1} onSave={onSave} onRefresh={onRefresh} />,
    );
    const editable = screen.getByTestId('markdown-editable');
    editable.textContent = 'Unsaved local document';
    fireEvent.input(editable);
    rerender(<MarkdownArtifactEditor markdown='New remote document' sourceRevision={2} onSave={onSave} onRefresh={onRefresh} />);
    expect(screen.getByText('chat.writerMarkdown.externalUpdate')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'common.refresh' }));
    expect(onRefresh).toHaveBeenCalledOnce();
    expect(editable).toHaveTextContent('Unsaved local document');
    fireEvent.click(screen.getByRole('button', { name: 'chat.writerMarkdown.useRemoteVersion' }));
    expect(container.querySelector('.writer-markdown-editor__surface')).toHaveAttribute('data-markdown', 'New remote document');
    expect(screen.queryByText('chat.writerMarkdown.externalUpdate')).toBeNull();
    expect(onSave).not.toHaveBeenCalled();
  });

  it('resets source tracking when accepting a remote version with formatting and margins', async () => {
    const onSave = vi.fn();
    const onContentChange = vi.fn();
    const remote = '\nFresh **remote**.\n\n';
    const { rerender } = renderMarkdownInEditMode(<MarkdownArtifactEditor markdown='Old **source**.' sourceRevision={1} onSave={onSave} onContentChange={onContentChange} />);
    const editable = screen.getByTestId('markdown-editable');
    editable.textContent = 'Unsaved local changes.';
    fireEvent.input(editable);
    rerender(<MarkdownArtifactEditor markdown={remote} sourceRevision={2} onSave={onSave} onContentChange={onContentChange} />);
    fireEvent.click(screen.getByRole('button', { name: 'chat.writerMarkdown.useRemoteVersion' }));
    await waitFor(() => expect(onContentChange).toHaveBeenLastCalledWith(remote));
    vi.useFakeTimers();
    try {
      await act(async () => { await vi.advanceTimersByTimeAsync(16000); });
      expect(onSave).not.toHaveBeenCalled();
    } finally { vi.useRealTimers(); }
    expect(screen.queryByText('chat.writerMarkdown.externalUpdate')).toBeNull();
  });

  it('saves the explicitly chosen local version against the refreshed revision', async () => {
    const onSave = vi.fn(async () => ({ markdown: 'Local document', revision: 3 }));
    const { rerender } = renderMarkdownInEditMode(
      <MarkdownArtifactEditor markdown='Original document' sourceRevision={1} onSave={onSave} onRefresh={vi.fn()} />,
    );
    const editable = screen.getByTestId('markdown-editable');
    editable.textContent = 'Local document';
    fireEvent.input(editable);
    rerender(<MarkdownArtifactEditor markdown='New remote document' sourceRevision={2} onSave={onSave} onRefresh={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: 'chat.writerMarkdown.saveLocalVersion' }));
    await waitFor(() => expect(onSave).toHaveBeenCalledWith('Local document', 2, 'draft', undefined));
    await waitFor(() => expect(screen.queryByText('chat.writerMarkdown.externalUpdate')).toBeNull());
  });
});

describe('MarkdownArtifactEditor autosave', () => {
  it('exposes unsaved Markdown for copying without invoking save', () => {
    const onSave = vi.fn();
    let snapshot: (() => unknown) | undefined;
    renderMarkdownInEditMode(
      <SlotEditingContext.Provider value={{
        setEditing: vi.fn(),
        registerFlush: () => () => undefined,
        registerFooterAction: () => () => undefined,
        registerSnapshot: (_key, read) => { snapshot = read; return () => undefined; },
      }}>
        <MarkdownArtifactEditor markdown='Initial draft' sourceRevision={7}
          editingKey='copy:document' onSave={onSave} />
      </SlotEditingContext.Provider>,
    );
    const editable = screen.getByTestId('markdown-editable');
    editable.textContent = 'Unsaved copy snapshot';
    fireEvent.input(editable);
    expect(snapshot?.()).toBe('Unsaved copy snapshot');
    expect(onSave).not.toHaveBeenCalled();
  });

  it('groups Writer edits across working-draft autosaves until five seconds after the last edit', async () => {
    vi.useFakeTimers();
    const save = vi.fn(async (_text: string, base: number, _mode?: string) => base + 1);
    const view = renderMarkdownInEditMode(<MarkdownArtifactEditor markdown='Initial' sourceRevision={1} writerCheckpoints onSave={save} />);
    try {
      const field = screen.getByTestId('markdown-editable');
      const type = (text: string) => { field.textContent = text; fireEvent.input(field); };
      const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
      type('First edit');
      await advance(1500);
      type('Last edit');
      await advance(4999);
      expect(save.mock.calls.map(call => call[2])).toEqual(['draft', 'draft']);
      await advance(1);
      expect(save).toHaveBeenLastCalledWith('Last edit', 3, 'checkpoint', undefined);
      await advance(6000);
      expect(save).toHaveBeenCalledTimes(3);
    } finally {
      view.unmount();
      vi.useRealTimers();
    }
  });

  it('uses a checkpoint when pending edits are flushed at a version boundary', async () => {
    const onSave = vi.fn(async () => 8);
    let flush: (() => Promise<boolean>) | undefined;
    renderMarkdownInEditMode(
      <SlotEditingContext.Provider value={{
        setEditing: vi.fn(),
        registerFlush: (_key, callback) => {
          flush = callback;
          return () => undefined;
        },
        registerFooterAction: () => () => undefined,
      }}>
        <MarkdownArtifactEditor
          markdown='Initial draft'
          sourceRevision={7}
          editingKey='writer:document'
          onSave={onSave}
        />
      </SlotEditingContext.Provider>,
    );
    const editable = screen.getByTestId('markdown-editable');
    editable.textContent = 'Checkpoint edit';
    fireEvent.input(editable);

    await waitFor(() => expect(flush).toBeDefined());
    await act(async () => {
      expect(await flush?.()).toBe(true);
    });

    expect(onSave).toHaveBeenCalledWith('Checkpoint edit', 7, 'checkpoint', undefined);
  });

  it('replaces clean backend updates without remounting or moving the viewport', async () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      callback(0);
      return 0;
    });
    const { container } = renderMarkdownInEditMode(<BackendUpdateHarness />);
    const surface = container.querySelector<HTMLElement>('.writer-markdown-editor__surface');
    const editable = screen.getByTestId('markdown-editable');
    expect(surface).not.toBeNull();
    surface!.scrollTop = 180;
    editable.focus();
    window.getSelection()?.removeAllRanges();

    fireEvent.click(screen.getByRole('button', { name: 'update backend' }));

    await waitFor(() => {
      expect(surface?.dataset.markdown).toBe('Backend replacement');
    });
    expect(container.querySelector('.writer-markdown-editor__surface')).toBe(surface);
    expect(surface!.scrollTop).toBe(180);
    expect(document.activeElement).toBe(editable);
    expect(screen.queryByText('chat.writerMarkdown.externalUpdate')).toBeNull();
  });

  it('adopts changed content returned by the save without moving the viewport', async () => {
    vi.useFakeTimers();
    try {
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
        callback(0);
        return 0;
      });
      let resolveSave: ((result: { markdown: string; revision: number }) => void) | undefined;
      const onSave = vi.fn(() => new Promise<{ markdown: string; revision: number }>((resolve) => {
        resolveSave = resolve;
      }));
      const { container } = renderMarkdownInEditMode(
        <MarkdownArtifactEditor
          markdown='Initial draft'
          sourceRevision={7}
          onSave={onSave}
        />,
      );
      const surface = container.querySelector<HTMLElement>('.writer-markdown-editor__surface');
      const editable = screen.getByTestId('markdown-editable');
      surface!.scrollTop = 140;
      editable.focus();
      window.getSelection()?.removeAllRanges();
      editable.textContent = 'Local draft';
      fireEvent.input(editable);

      await act(async () => {
        vi.advanceTimersByTime(1_000);
      });
      expect(onSave).toHaveBeenCalledWith('Local draft', 7, 'draft', undefined);
      await act(async () => {
        resolveSave?.({ markdown: 'Backend normalized draft', revision: 8 });
        await Promise.resolve();
      });
      const currentSurface = container.querySelector<HTMLElement>('.writer-markdown-editor__surface');
      expect(currentSurface?.dataset.markdown).toBe('Backend normalized draft');
      expect(currentSurface).toBe(surface);
      expect(currentSurface!.scrollTop).toBe(140);
      expect(document.activeElement).toBe(editable);
      expect(screen.queryByText('chat.writerMarkdown.externalUpdate')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('silently saves only after input has been idle for one second', async () => {
    vi.useFakeTimers();
    try {
      const onSave = vi.fn(async () => 8);
      renderMarkdownInEditMode(
        <MarkdownArtifactEditor
          markdown='Initial draft'
          sourceRevision={7}
          onSave={onSave}
        />,
      );
      const editable = screen.getByTestId('markdown-editable');

      await act(async () => {
        vi.advanceTimersByTime(2_000);
      });
      expect(onSave).not.toHaveBeenCalled();

      editable.textContent = 'First edit';
      fireEvent.input(editable);
      await act(async () => {
        vi.advanceTimersByTime(700);
      });
      editable.textContent = 'Final edit';
      fireEvent.input(editable);
      await act(async () => {
        vi.advanceTimersByTime(999);
      });
      expect(onSave).not.toHaveBeenCalled();

      await act(async () => {
        vi.advanceTimersByTime(1);
        await Promise.resolve();
      });
      expect(onSave).toHaveBeenCalledTimes(1);
      expect(onSave).toHaveBeenCalledWith('Final edit', 7, 'draft', undefined);
      expect(screen.getByText('chat.writerMarkdown.saved')).toHaveAttribute('role', 'status');
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps edits made during a save and persists them in a follow-up request', async () => {
    vi.useFakeTimers();
    try {
      let resolveFirstSave: ((revision: number) => void) | undefined;
      const onSave = vi.fn((markdown: string) => (
        markdown === 'First edit'
          ? new Promise<number>((resolve) => { resolveFirstSave = resolve; })
          : Promise.resolve(9)
      ));
      renderMarkdownInEditMode(
        <MarkdownArtifactEditor
          markdown='Initial draft'
          sourceRevision={7}
          onSave={onSave}
        />,
      );
      const editable = screen.getByTestId('markdown-editable');

      editable.textContent = 'First edit';
      fireEvent.input(editable);
      await act(async () => {
        vi.advanceTimersByTime(1_000);
      });
      expect(onSave).toHaveBeenCalledWith('First edit', 7, 'draft', undefined);

      editable.textContent = 'Second edit';
      fireEvent.input(editable);
      await act(async () => {
        resolveFirstSave?.(8);
        await Promise.resolve();
      });
      await act(async () => {
        vi.advanceTimersByTime(999);
      });
      expect(onSave).toHaveBeenCalledTimes(1);

      await act(async () => {
        vi.advanceTimersByTime(1);
        await Promise.resolve();
      });
      expect(onSave).toHaveBeenCalledTimes(2);
      expect(onSave).toHaveBeenLastCalledWith('Second edit', 8, 'draft', undefined);
    } finally {
      vi.useRealTimers();
    }
  });
});

it('does not publish initial editor normalization as a content edit', async () => {
  const source = 'https://example.org\n';
  const normalized = '[https://example.org](https://example.org)';
  const onContentChange = vi.fn();
  render(<MarkdownArtifactEditor markdown={source} sourceRevision={1} onSave={async()=>1} onContentChange={onContentChange} />);
  await act(async () => { mdxMocks.onChange?.(normalized, true); });
  expect(onContentChange.mock.calls.map(([value]) => value)).not.toContain(normalized);
});

it('does not publish attempted edits made in read-only source mode', async () => {
  const onContentChange = vi.fn();
  render(<MarkdownArtifactEditor markdown={'Alpha\n'} sourceRevision={1} onSave={async()=>1} onContentChange={onContentChange} />);
  document.querySelector('details.writer-document-options')?.setAttribute('open', '');
  fireEvent(document.querySelector('details.writer-document-options')!, new Event('toggle'));
 fireEvent.click(screen.getByRole('button', {name:'chat.writerSource.source'}));
  const input = screen.getByRole('textbox', {name:'chat.writerSource.source'});
  expect(input).toHaveAttribute('readonly');
  fireEvent.change(input, {target:{value:'\nAlpha\n\n'}});
  expect(onContentChange.mock.calls.map(([value]) => value)).not.toContain('\nAlpha\n\n');
});

it('ignores source edits when switching back to the rich editor', () => {
 const {container}=renderMarkdownInEditMode(<MarkdownArtifactEditor markdown='Original paragraph' sourceRevision={1} onSave={async()=>1} />);
 document.querySelector('details.writer-document-options')?.setAttribute('open', '');
 fireEvent(document.querySelector('details.writer-document-options')!, new Event('toggle'));
 fireEvent.click(screen.getByRole('button',{name:'chat.writerSource.source'}));
 fireEvent.change(screen.getByRole('textbox',{name:'chat.writerSource.source'}),{target:{value:'Changed paragraph'}});
 document.querySelector('details.writer-document-options')?.setAttribute('open', '');
 fireEvent(document.querySelector('details.writer-document-options')!, new Event('toggle'));
 fireEvent.click(screen.getByRole('button',{name:'chat.writerLocal.backToDocument'}));
 expect(container.querySelector('.writer-markdown-editor__surface')).toHaveAttribute('data-markdown','Original paragraph');
});

it('preserves source spelling across successive rich-text saves', async () => {
 const source = 'Old https://example.org A & B.\n';
 const normalized = 'Old [https://example.org](https://example.org) A \\& B.';
 let revision=1;
 const onSave=vi.fn(async(markdown:string)=>({markdown,revision:++revision}));
 renderMarkdownInEditMode(<MarkdownArtifactEditor markdown={source} sourceRevision={1} onSave={onSave} />);
 await act(async()=>mdxMocks.onChange?.(normalized,true));
 await act(async()=>mdxMocks.onChange?.(normalized.replace('Old','First'),false));
 await waitFor(()=>expect(onSave).toHaveBeenCalledTimes(1),{timeout:2500});
 expect(onSave.mock.calls[0][0]).toBe(source.replace('Old','First'));
 await act(async()=>mdxMocks.onChange?.(normalized.replace('Old','Second'),false));
 await waitFor(()=>expect(onSave).toHaveBeenCalledTimes(2),{timeout:2500});
 expect(onSave.mock.calls[1][0]).toBe(source.replace('Old','Second'));
});


describe('multi-paragraph review while editing', () => {
  const source = 'First\n\nKeep\n\nLast';
  const result = { results: [
    { target: { target_start: 0, target_end: 5 }, preview: { old_text: 'First', new_text: 'Clear' } },
    { target: { target_start: 13, target_end: 17 }, preview: { old_text: 'Last', new_text: 'Better' } },
  ] } as import('@/modules/chat/utils/request').RewriteSelectionPreview;
  function Review({ onSave }: { onSave: (text: string, revision: number) => Promise<{ markdown: string; revision: number }> }) {
    const [reviewing, setReviewing] = useState(false);
    return <><button onClick={() => setReviewing(true)}>Review suggestions</button><MarkdownArtifactEditor markdown={source} sourceRevision={3} onSave={onSave}
      rewritePreview={reviewing ? { paragraph: document.createElement('p'), sourceMarkdown: source, sessionId: '', slotId: '', listIndex: 0, preview: result } : null}
      onRewritePreviewApplied={() => setReviewing(false)} onRewritePreviewRejected={() => setReviewing(false)} /></>;
  }
  function startReview(onSave: React.ComponentProps<typeof Review>['onSave']) {
    renderMarkdownInEditMode(<Review onSave={onSave} />);
    fireEvent.click(screen.getByRole('button', { name: 'Review suggestions' }));
  }
  it('applies only reviewed paragraphs and retains edits made during the save', async () => {
    let finish!: (result: { markdown: string; revision: number }) => void;
    const save = vi.fn().mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }))
      .mockImplementation(async (markdown, revision) => ({ markdown, revision: revision + 1 }));
    startReview(save);
    act(() => mdxMocks.onChange?.('First\n\nEdited elsewhere\n\nLast'));
    fireEvent.click(screen.getByRole('button', { name: 'chat.artifactRewrite.batchApply' }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
    expect(save.mock.calls[0][0]).toBe('Clear\n\nEdited elsewhere\n\nBetter');
    act(() => mdxMocks.onChange?.('Clear\n\nTyping during save\n\nBetter'));
    await act(async () => finish({ markdown: save.mock.calls[0][0], revision: 4 }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2), { timeout: 2500 });
    expect(save.mock.calls[1][0]).toBe('Clear\n\nTyping during save\n\nBetter');
  });
  it('rejecting review leaves the edited draft intact', async () => {
    const save = vi.fn(async (markdown: string, revision: number) => ({ markdown, revision: revision + 1 }));
    startReview(save);
    act(() => mdxMocks.onChange?.('First\n\nEdited elsewhere\n\nLast'));
    fireEvent.click(screen.getByRole('button', { name: 'chat.artifactRewrite.batchReject' }));
    await waitFor(() => expect(save).toHaveBeenCalled(), { timeout: 2500 });
    expect(save.mock.calls[0][0]).toBe('First\n\nEdited elsewhere\n\nLast');
  });
  it('accepts paragraphs separately and keeps intervening edits in the later save', async () => {
    const save = vi.fn(async (markdown: string, revision: number) => ({ markdown, revision: revision + 1 }));
    startReview(save);
    const first = screen.getAllByRole('group', { name: 'chat.artifactRewrite.batchParagraph' })[0];
    fireEvent.click(within(first).getByRole('button', { name: 'chat.artifactRewrite.paragraphApply' }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
    expect(save.mock.calls[0][0]).toBe('Clear\n\nKeep\n\nLast');
    await waitFor(() => expect(screen.getAllByRole('group', { name: 'chat.artifactRewrite.batchParagraph' })).toHaveLength(1));
    act(() => mdxMocks.onChange?.('Clear\n\nEdited between decisions\n\nLast'));
    fireEvent.click(screen.getByRole('button', { name: 'chat.artifactRewrite.batchApply' }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2));
    expect(save.mock.calls[1][0]).toBe('Clear\n\nEdited between decisions\n\nBetter');
    await waitFor(() => expect(screen.queryByRole('button', { name: 'chat.artifactRewrite.batchApply' })).not.toBeInTheDocument());
  });
  it('keeps a changed review target instead of overwriting it', async () => {
    const save = vi.fn(async (markdown: string, revision: number) => ({ markdown, revision: revision + 1 }));
    startReview(save);
    act(() => mdxMocks.onChange?.('Changed target\n\nKeep\n\nLast'));
    expect(screen.getAllByRole('button', { name: 'chat.artifactRewrite.paragraphApply' })[0]).toBeDisabled();
    expect(screen.getByText('chat.writerLocal.expired')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'chat.writerLocal.applyRemaining' }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
    expect(save.mock.calls[0][0]).toBe('Changed target\n\nKeep\n\nBetter');
  });
});
