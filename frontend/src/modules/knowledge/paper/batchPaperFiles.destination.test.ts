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
  const selection = { file: new File(['pdf'], 'same.pdf'), path: 'same.pdf' };
  const [ordinary] = await recognizeFile(selection, 'library', async () => data, null, null);
  expect(ordinary.target).toBeUndefined();
  expect(ordinary.state).toBe('skipped');
  expect(ordinary.reason).toContain('文献详情');
  const [fromDetail] = await recognizeFile(selection, 'library', async () => data, null, existing.id);
  expect(fromDetail.target?.id).toBe(existing.id);
  expect(fromDetail.state).toBe('ready');
});
