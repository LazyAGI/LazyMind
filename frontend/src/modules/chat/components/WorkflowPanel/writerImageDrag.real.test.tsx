import { act, fireEvent, render, waitFor } from '@testing-library/react';
import { createRef, useState } from 'react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import {
  createRootEditorSubscription$, headingsPlugin, imagePlugin, linkPlugin, MDXEditor,
  realmPlugin, type MDXEditorMethods,
} from '@mdxeditor/editor';
import { REDO_COMMAND, UNDO_COMMAND, type LexicalEditor } from 'lexical';
import i18n from '@/i18n';
import { renderMarkdownInEditMode } from '@/test/markdownEditMode';
import { WriterImageGroupContext, writerImageGroupPlugin } from './writerImageGroupPlugin';
import { imageGroupMarkdown, markdownImageCandidates, type WriterImageGroup } from './writerImageGroups';
import { MarkdownArtifactEditor } from './MarkdownArtifactEditor';

const originalHitTest = Object.getOwnPropertyDescriptor(document, 'elementFromPoint');
afterEach(async () => {
  fireEvent.keyDown(window, { key: 'Escape' });
  // Drag cleanup suppresses the click following mouseup until the next event loop turn.
  await new Promise(resolve => window.setTimeout(resolve, 0));
  vi.restoreAllMocks(); vi.unstubAllGlobals();
  if (originalHitTest) Object.defineProperty(document, 'elementFromPoint', originalHitTest);
  else Reflect.deleteProperty(document, 'elementFromPoint');
});

beforeEach(() => {
  vi.stubGlobal('Image', function () {
    const image = document.createElement('img');
    Object.defineProperty(image, 'src', {
      set(value: string) { image.setAttribute('src', value); queueMicrotask(() => image.dispatchEvent(new Event('load'))); },
      get() { return image.getAttribute('src') ?? ''; },
    });
    return image;
  });
});

it.each([null, '', 'Original text '])('reorders images, retaining links, dimensions and undo history (%s)', async prefix => {
  await i18n.changeLanguage('en-US');
  let editor!: LexicalEditor;
  const captureEditor = realmPlugin({ init(realm) {
    realm.pub(createRootEditorSubscription$, value => { editor = value; return () => {}; });
  } });
  const methods = createRef<MDXEditorMethods>();
  const single = '![Single](https://example.com/c.png)';
  const link = '(https://example.com/article "Article")';
  const original = prefix === null ? single : `[${prefix}${single}]${link}`;
  const moved = prefix === null ? single : `[${single}]${link}`;
  const source = `# Heading\n\n![A](https://example.com/a.png)\n<img src="https://example.com/b.png" width="96" alt="B" />\n\nBody\n\nNext paragraph\n\n${original}`;
  const initialGroups: WriterImageGroup[] = [{ layout: 'sliding', images: [
    { source: 'https://example.com/a.png', occurrence: 0 }, { source: 'https://example.com/b.png', occurrence: 0 },
  ] }];
  let savedGroups = initialGroups;
  function Editor() {
    const [groups, setGroups] = useState(initialGroups);
    return <WriterImageGroupContext.Provider value={{ groups, onChange: value => { savedGroups = value; setGroups(value); } }}>
    <div data-testid='viewport' style={{ overflowY: 'auto' }}>
      <MDXEditor ref={methods} markdown={source} suppressHtmlProcessing plugins={[headingsPlugin(), imagePlugin(), linkPlugin(), writerImageGroupPlugin(), captureEditor()]} />
    </div>
    </WriterImageGroupContext.Provider>;
  }
  const view = render(<Editor />);
  await waitFor(() => {
    const grouped = view.container.querySelectorAll<HTMLImageElement>('.writer-image-group-images img');
    expect(Array.from(grouped, image => image.alt)).toEqual(['A', 'B']);
    expect(view.getByAltText('Single')).toBeInTheDocument();
  });
  expect(view.container.querySelector('[data-writer-figure-handle]')).toBeNull();
  const viewport = view.getByTestId('viewport');
  vi.spyOn(viewport, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 400, 240));
  Object.defineProperties(viewport, { clientHeight: { value: 240 }, scrollHeight: { value: 1200 } });
  const images = () => Array.from(view.container.querySelectorAll('img')).map(image => image.alt);
  const drag = (image: HTMLImageElement, target: HTMLElement, x: number, y: number) => {
    Object.defineProperty(document, 'elementFromPoint', { configurable: true, value: () => target });
    vi.spyOn(image, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 80, 80));
    fireEvent.mouseDown(image, { button: 0, clientX: 10, clientY: 10 });
    fireEvent.mouseMove(window, { clientX: x, clientY: y });
  };
  const before = methods.current!.getMarkdown();
  const second = view.getByAltText('B');
  vi.spyOn(second, 'getBoundingClientRect').mockReturnValue(new DOMRect(100, 0, 80, 80));
  const rail = second.closest<HTMLElement>('.writer-image-group-images')!;
  rail.style.overflowX = 'auto';
  vi.spyOn(rail, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 200, 100));
  Object.defineProperties(rail, { clientWidth: { value: 200 }, scrollWidth: { value: 600 } });
  drag(view.getByAltText('A') as HTMLImageElement, rail, 190, 40);
  expect(methods.current!.getMarkdown()).toBe(before);
  expect(rail.scrollLeft).toBeGreaterThan(0);
  await act(async () => fireEvent.mouseUp(window, { clientX: 190, clientY: 40 }));
  await waitFor(() => expect(images()).toEqual(['B', 'A', 'Single']));
  expect(view.getByAltText('B')).toHaveAttribute('width', '96');
  expect(view.container.querySelector('.writer-image-group')).toHaveAttribute('data-layout', 'sliding');
  await act(async () => { editor.dispatchCommand(UNDO_COMMAND, undefined); });
  await waitFor(() => expect(images()).toEqual(['A', 'B', 'Single']));
  await act(async () => { editor.dispatchCommand(REDO_COMMAND, undefined); });
  await waitFor(() => expect(images()).toEqual(['B', 'A', 'Single']));

  const heading = view.getByRole('heading');
  vi.spyOn(heading, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 100, 300, 30));
  drag(view.getByAltText('Single') as HTMLImageElement, heading.parentElement!, 100, 95);
  await act(async () => fireEvent.mouseUp(window, { clientX: 100, clientY: 95 }));
  await waitFor(() => expect(methods.current!.getMarkdown().startsWith(moved)).toBe(true));
  if (prefix) expect(view.getByRole('link', { name: prefix.trim() })).toHaveAttribute('href', 'https://example.com/article');
  expect(methods.current!.getMarkdown()).not.toContain(`[]${link}`);
  expect(view.getByText('Body')).toBeInTheDocument();
  expect(view.getByAltText('B')).toHaveAttribute('width', '96');
  await act(async () => { editor.dispatchCommand(UNDO_COMMAND, undefined); });
  await waitFor(() => expect(images()).toEqual(['B', 'A', 'Single']));

  vi.spyOn(view.getByText('Body').closest('p')!, 'getBoundingClientRect').mockReturnValue(new DOMRect(22, 180, 300, 40));
  vi.spyOn(view.getByText('Next paragraph').closest('p')!, 'getBoundingClientRect').mockReturnValue(new DOMRect(22, 270, 300, 40));
  const beforeMoveGroups = savedGroups;
  drag(view.getByAltText('A') as HTMLImageElement, editor.getRootElement()!, 100, 245);
  await act(async () => fireEvent.mouseUp(window, { clientX: 100, clientY: 245 }));
  await waitFor(() => expect(methods.current!.getMarkdown()).toContain('Body\n\n![A](https://example.com/a.png)\n\nNext paragraph'));
  expect(savedGroups).toEqual([]);
  await act(async () => { editor.dispatchCommand(UNDO_COMMAND, undefined); });
  await waitFor(() => expect(savedGroups).toEqual(beforeMoveGroups));
  expect(view.container.querySelector('.writer-image-group')).toHaveAttribute('data-layout', 'sliding');

  let nextFrame!: FrameRequestCallback;
  vi.spyOn(window, 'requestAnimationFrame').mockImplementation(callback => { nextFrame = callback; return 1; });
  const unchanged = methods.current!.getMarkdown();
  viewport.scrollTop = 120;
  drag(view.getByAltText('Single') as HTMLImageElement, document.body, 120, 600);
  const first = viewport.scrollTop;
  expect(first).toBeGreaterThan(120);
  nextFrame(16);
  const lower = viewport.scrollTop;
  expect(lower).toBeGreaterThan(first);
  fireEvent.mouseMove(window, { clientX: 120, clientY: -200 }); nextFrame(32);
  expect(viewport.scrollTop).toBeLessThan(lower);
  await act(async () => fireEvent.mouseUp(window, { clientX: 120, clientY: -200 }));
  expect(methods.current!.getMarkdown()).toBe(unchanged);
  expect(document.querySelector('.writer-image-drag-preview')).toBeNull();
  drag(view.getByAltText('Single') as HTMLImageElement, heading.parentElement!, 100, 95);
  fireEvent.keyDown(window, { key: 'Escape' });
  await act(async () => fireEvent.mouseUp(window, { clientX: 100, clientY: 95 }));
  expect(methods.current!.getMarkdown()).toBe(unchanged);
});

it('uses only the image for a partially scrolled preview drag from the selected wrapper', async () => {
  const onSave = vi.fn();
  const view = render(<MarkdownArtifactEditor markdown="![Source](https://example.com/a.png)" sourceRevision={1} onSave={onSave} />);
  const image = await view.findByAltText('Source');
  fireEvent.click(image);
  await waitFor(() => expect(image.parentElement).toHaveAttribute('draggable', 'true'));
  vi.spyOn(image, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, -80, 300, 600));
  Object.defineProperty(image, 'naturalWidth', { value: 600 });
  const drawImage = vi.fn();
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage } as unknown as CanvasRenderingContext2D);
  const setDragImage = vi.fn();
  const drag = new MouseEvent('dragstart', { bubbles: true, clientX: 110, clientY: 40 });
  Object.defineProperty(drag, 'dataTransfer', { value: { setDragImage } });
  fireEvent(image.parentElement!, drag);
  expect(drawImage).toHaveBeenCalledWith(image, 0, 0, 300, 600);
  expect(setDragImage).toHaveBeenCalledWith(expect.any(HTMLCanvasElement), 100, 120);
  expect(onSave).not.toHaveBeenCalled();
});

it('labels insertion and merge zones on a scrolled image and clears feedback on cancel', async () => {
  await i18n.changeLanguage('en-US');
  const markdown = '![Source](https://example.com/a.png)\n\nBody\n\n![Target](https://example.com/b.png)';
  const view = renderMarkdownInEditMode(<MarkdownArtifactEditor markdown={markdown} sourceRevision={1} onSave={async () => 2} />);
  await waitFor(() => expect(view.getByAltText('Source').closest('[contenteditable]')).toHaveAttribute('contenteditable', 'true'));
  const source = view.getByAltText('Source');
  const target = await view.findByAltText('Target');
  const host = target.closest<HTMLElement>('[data-editor-block-type="image"]')!;
  vi.spyOn(target.closest('p')!, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, -80, 300, 600));
  vi.spyOn(target, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, -80, 300, 600));
  vi.spyOn(host, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, -80, 300, 600));
  Object.defineProperty(document, 'elementFromPoint', { configurable: true, value: () => target });
  fireEvent.mouseDown(source, { button: 0, clientX: 20, clientY: 20 });
  let nextFrame!: FrameRequestCallback;
  vi.spyOn(window, 'requestAnimationFrame').mockImplementation(callback => { nextFrame = callback; return 1; });
  fireEvent.mouseMove(window, { clientX: 250, clientY: 40 });
  const hint = document.querySelector('.writer-image-drag-hint')!;
  expect(hint).toHaveTextContent('Insert image before');
  fireEvent.mouseMove(window, { clientX: 250, clientY: 200 });
  nextFrame(16);
  const marker = host.querySelector<HTMLElement>(':scope > .writer-image-drag-indicator')!;
  expect(marker).toHaveAttribute('data-position', 'merge-after');
  expect(marker.style.top).toBe('0px');
  expect(hint).toHaveTextContent('Merge into sliding gallery');
  fireEvent.mouseMove(window, { clientX: 250, clientY: 495 });
  nextFrame(32);
  expect(hint).toHaveTextContent('Insert image after');
  fireEvent.keyDown(window, { key: 'Escape' });
  expect(host).not.toHaveClass('writer-image-merge-host');
  expect(marker).not.toBeInTheDocument();
  expect(hint).not.toBeInTheDocument();
});

it('undoes a toolbar deletion without first selecting the image or refocusing the text', async () => {
  await i18n.changeLanguage('en-US');
  const markdown = 'Before\n\n![Coast](https://example.com/coast.png)\n\nAfter';
  const view = renderMarkdownInEditMode(<MarkdownArtifactEditor markdown={markdown} sourceRevision={1} onSave={async () => 2} />);
  const remove = await view.findByTitle('Delete image');
  const editor = remove.closest('[contenteditable="true"]');
  remove.focus();
  fireEvent.click(remove);
  await waitFor(() => expect(view.queryByAltText('Coast')).toBeNull());
  await waitFor(() => expect(editor).toHaveFocus());
  fireEvent.keyDown(document.activeElement!, { key: 'z', ctrlKey: true });
  expect(await view.findByAltText('Coast')).toBeInTheDocument();
});

it('keeps the surviving images in their sliding gallery after deleting the middle image', async () => {
  await i18n.changeLanguage('en-US');
  const content = ['First', 'Second', 'Third'].map(name => `![${name}](https://example.com/${name}.png)`).join('\n\n');
  const images = markdownImageCandidates(content)[0].images;
  const markdown = imageGroupMarkdown(content, [{ images, layout: 'sliding' }]);
  const view = renderMarkdownInEditMode(<MarkdownArtifactEditor markdown={markdown} sourceRevision={1} onSave={async () => 2} />);
  const image = await view.findByAltText('Second');
  const remove = image.closest('[data-editor-block-type="image"]')?.querySelector<HTMLButtonElement>('button[title="Delete image"]');
  expect(remove).toBeTruthy();
  await act(async () => fireEvent.click(remove!));
  await waitFor(() => expect(view.container.querySelector('.writer-image-group')).toHaveAttribute('data-image-count', '2'));
  expect(view.container.querySelector('.writer-image-group')).toHaveAttribute('data-layout', 'sliding');
  expect(view.queryByAltText('Second')).toBeNull();
});
