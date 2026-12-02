import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { useState } from 'react';
import PdfImportReview from './PdfImportReview';
import { paperFixture } from './__tests__/fixtures';
import type { PaperMetadata } from './model';
afterEach(cleanup);
const paper = paperFixture({ metadata: { title: 'Recognized title', authors: [], year: 0 } });
const defaults = { metadata: paper, papers: [], candidateIds: [], fixedTarget: false, conflict: false, requiresConfirmation: false, confirmed: false, disabled: false, onTargetChange: vi.fn(), onConfirmedChange: vi.fn() };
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
});
it('does not edit existing target metadata when associating an attachment', () => {
 render(<PdfImportReview {...defaults} target={paper} draftMetadata={paper.metadata} onMetadataChange={vi.fn()} />);
 expect(screen.queryByRole('textbox', { name: '题名' })).not.toBeInTheDocument();
});
