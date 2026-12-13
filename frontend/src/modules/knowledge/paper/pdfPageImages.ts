import { pdfjs } from 'react-pdf';
import type { RecognizedPdfMetadata } from '../api/academicReferences';

type PdfDocument = Awaited<ReturnType<typeof pdfjs.getDocument>['promise']>;

export async function unresolvedPageImages(document: PdfDocument, pages: string[], fields: RecognizedPdfMetadata) {
    const candidates = pages.map((text, index) => ({ text, index })).filter(({ text, index }) =>
        index < 2 || (!fields.abstract && /摘\s*要|提要|abstract/i.test(text))
        || ((!fields.venue || !fields.year) && /年\s*第?\s*\d+\s*期|journal|proceedings/i.test(text)));
    const images: string[] = [];
    for (const { text, index } of candidates) {
        const page = await document.getPage(index + 1).catch(() => null);
        if (!page) continue;
        if (text.trim()) {
            const ops = (await page.getOperatorList()).fnArray;
            if (!ops.some(op => [pdfjs.OPS.paintImageXObject, pdfjs.OPS.paintInlineImageXObject,
                pdfjs.OPS.paintImageMaskXObject].includes(op))) continue;
        }
        const size = page.getViewport({ scale: 1 });
        const viewport = page.getViewport({ scale: 1600 / Math.max(size.width, size.height) });
        const canvas = window.document.createElement('canvas');
        canvas.width = Math.ceil(viewport.width);
        canvas.height = Math.ceil(viewport.height);
        try {
            await page.render({ canvas, viewport }).promise;
            for (const quality of [0.8, 0.55]) {
                const jpeg = canvas.toDataURL('image/jpeg', quality).split(',')[1];
                if (jpeg && jpeg.length <= 800000) {
                    images.push(jpeg);
                    break;
                }
            }
        } finally {
            canvas.width = canvas.height = 0;
        }
        if (images.length === 2) break;
    }
    return images;
}
