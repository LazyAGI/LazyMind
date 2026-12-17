import { describe, expect, it } from 'vitest';
import { readPrintedFields } from './pdfFrontMatter';

describe('printed abstract fallback', () => {
    it('stops before a multi-panel diagram even when its first label touches the last sentence', () => {
        const first = 'Abstract\nWe study resid-\nual models.(a) Standard (b) Expanded (c) Proposed\nLayer ℱ\nx!\nFigure 1 | Designs\n*Core contributors.\narXiv:2512.24880v2';
        expect(readPrintedFields([first, 'Contents\n1 Introduction']).abstract).toBe('We study residual models.');
        expect(readPrintedFields([first]).abstract).toBe('We study residual models.');
    });

    it('does not treat an ordinary enumeration or a reference to a figure as a panel boundary', () => {
        const body = 'We compare (a) speed and (b) space.\nFigure 1.2 shows the results.';
        expect(readPrintedFields(['Abstract\n' + body + '\n1 Introduction']).abstract).toBe(body.replace('\n', ' '));
    });

    it('leaves the abstract unfilled when a figure caption follows unbounded figure text', () => {
        expect(readPrintedFields(['Abstract\nA finding.\nLayer ℱ\nx!\nFigure 1: Designs\n1 Introduction']).abstract).toBe('');
    });

    it.each(['Date: March 2, 2026', 'Correspondence: ada@example.org', 'Project Page: https://example.org/'])(
        'stops at a standalone publication field %s', field => {
            expect(readPrintedFields(['Abstract\nWe predict the date: tomorrow.\n' + field + '\n1 Introduction']).abstract)
                .toBe('We predict the date: tomorrow.');
        });

    it('keeps the hyphens in wrapped source URLs while repairing hyphenated prose', () => {
        const url = 'https://github.com/awslabs/optimizing-\nmultitask-training-\nthrough-dynamic-pipelines.';
        expect(readPrintedFields(['Abstract\nAn effi-\ncient tool: ' + url + '\nCCS Concepts: code']).abstract)
            .toBe('An efficient tool: ' + url.replaceAll('\n', ''));
    });
});
