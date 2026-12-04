import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { useState } from 'react';
import PdfImportReview from './PdfImportReview';
import { paperFixture } from './__tests__/fixtures';
import type { PaperMetadata } from './model';
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
const paper = paperFixture({ metadata: { title: 'Recognized title', authors: [], year: 0 } });
const defaults = { metadata: paper, conflict: false, requiresConfirmation: false, confirmed: false, disabled: false, onConfirmedChange: vi.fn() };
it('allows correcting title and authors before saving while leaving other fields to background completion', () => {
 function Review() {
  const [metadata, setMetadata] = useState<PaperMetadata>(paper.metadata);
  return <PdfImportReview {...defaults} draftMetadata={metadata} onMetadataChange={setMetadata} />;
 }
 render(<Review />);
 fireEvent.change(screen.getByRole('textbox', { name: '题名' }), { target: { value: 'Corrected title' } });
 fireEvent.change(screen.getByRole('textbox', { name: '作者（分号分隔）' }), { target: { value: 'OpenAI; Research' } });
 expect(screen.getByRole('textbox', { name: '题名' })).toHaveValue('Corrected title');
 expect(screen.getByRole('textbox', { name: '作者（分号分隔）' })).toHaveValue('OpenAI; Research');
 expect(screen.queryByRole('spinbutton', { name: '年份' })).not.toBeInTheDocument();
 expect(screen.queryByRole('textbox', { name: 'DOI' })).not.toBeInTheDocument();
 expect(paper.metadata.title).toBe('Recognized title');
 expect(screen.queryByText('文件识别结果')).not.toBeInTheDocument();
 expect(screen.queryByText('保存到')).not.toBeInTheDocument();
 expect(screen.queryByRole('combobox', { name: 'PDF 关联论文' })).not.toBeInTheDocument();
});
it('does not edit existing target metadata when associating an attachment', () => {
 render(<PdfImportReview {...defaults} target={paper} draftMetadata={paper.metadata} onMetadataChange={vi.fn()} />);
 expect(screen.queryByRole('textbox', { name: '题名' })).not.toBeInTheDocument();
});
it('loads the PDF preview only after the user opens it', () => {
 const createObjectURL = vi.fn(() => 'blob:paper-preview');
 const revokeObjectURL = vi.fn();
 class PreviewURL extends URL {}
 Object.assign(PreviewURL, { createObjectURL, revokeObjectURL });
 vi.stubGlobal('URL', PreviewURL);
 render(<PdfImportReview {...defaults} file={new File(['PDF'], 'paper.pdf', { type: 'application/pdf' })} />);
 expect(screen.queryByTitle('PDF 首页预览')).not.toBeInTheDocument();
 fireEvent.click(screen.getByRole('button', { name: '查看 PDF 首页' }));
 expect(createObjectURL).toHaveBeenCalledOnce();
 expect(screen.getByTitle('PDF 首页预览')).toBeInTheDocument();
});
