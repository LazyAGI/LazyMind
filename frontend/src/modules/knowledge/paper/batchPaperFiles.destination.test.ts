import { expect, it, vi } from 'vitest';
import { libraryFixture, paperFixture } from './__tests__/fixtures';
import { recognizeFile } from './batchPaperFiles';
import { paperFromPdf } from './pdfMeta';

vi.mock('./pdfMeta', () => ({ paperFromPdf: vi.fn() }));
vi.mock('../utils/fileHash', () => ({ computeFileSha256: vi.fn().mockResolvedValue('new-hash') }));

it('skips a matching existing paper during ordinary import and uses the detail target when provided', async () => {
  const existing = paperFixture({ id: 'existing', metadata: { title: 'Same paper', authors: ['Ada Author'] } });
  const data = libraryFixture({ papers: [existing] });
  const incoming = paperFixture({ id: 'incoming', metadata: { title: 'Same paper', authors: ['Ada Author'] } });
  vi.mocked(paperFromPdf).mockResolvedValue({ ...incoming, identityVerified: true });
  const selection = { file: new File(['%PDF-1.7'], 'same.pdf'), path: 'same.pdf' };
  const [ordinary] = await recognizeFile(selection, 'library', async () => data, null, null);
  expect(ordinary.target).toBeUndefined();
  expect(ordinary.state).toBe('skipped');
  expect(ordinary.reason).toContain('文献详情');
  const [fromDetail] = await recognizeFile(selection, 'library', async () => data, null, existing.id);
  expect(fromDetail.target?.id).toBe(existing.id);
  expect(fromDetail.state).toBe('ready');
});

it('does not identify two differently named paths by a shared filename placeholder', async () => {
  const existing = paperFixture({ id: 'left', metadata: { title: 'paper', titleSource: 'filename' } });
  const data = libraryFixture({ papers: [existing] });
  vi.mocked(paperFromPdf).mockResolvedValue(paperFixture({ metadata: { title: '', authors: [] } }));
  const selection = { file: new File(['%PDF-1.7 newer scan'], 'paper.pdf'), path: 'right/nested/paper.pdf' };
  const [ordinary] = await recognizeFile(selection, 'library', async () => data, 'right', null);
  expect(ordinary.state).toBe('ready');
  expect(ordinary.paper?.folderId).toBe('right');
  expect(ordinary.paper?.metadata).toMatchObject({ title: 'paper', titleSource: 'filename' });

  vi.mocked(paperFromPdf).mockResolvedValue(paperFixture({ metadata: { title: 'paper', authors: [] } }));
  const [withTitle] = await recognizeFile(selection, 'library', async () => data, null, null);
  expect(withTitle.state).toBe('ready');
});
