import { pdfDocumentOptions } from '@/components/ui/pdfDocumentOptions';
import { pdfjs } from 'react-pdf';
import { createPaperRecord, identifiersInText } from './model';
import { unresolvedPageImages } from './pdfPageImages';
import { beforeReferences, isPdfPlatformName, readFirstPageLayout, readPrintedFields } from './pdfFrontMatter';
import { extractPdfTitle, pdfTitlesMatch, textLines } from './pdfTitle';
import { previewPaperLink, recognizePdfMetadata, type RecognizedPdfMetadata } from '../api/academicReferences';
import type { PdfPaper } from './pdfAssociation';
import workerUrl from '@react-pdf-worker/pdf.worker.min.mjs?url';

pdfjs.GlobalWorkerOptions.workerSrc = workerUrl;

function fillMissing(fields: RecognizedPdfMetadata, additional: RecognizedPdfMetadata): RecognizedPdfMetadata {
    return { kind: 'paper', title: fields.title || additional.title,
        authors: fields.authors?.length ? fields.authors : additional.authors,
        abstract: fields.abstract || additional.abstract, venue: fields.venue || additional.venue,
        year: fields.year || additional.year, doi: fields.doi || additional.doi,
        arxiv_id: fields.arxiv_id || additional.arxiv_id };
}

export async function paperFromPdf(file: File, datasetId?: string, onOpened?: () => void): Promise<PdfPaper> {
    const document = await pdfjs.getDocument({ ...pdfDocumentOptions, data: new Uint8Array(await file.arrayBuffer()) }).promise;
    try {
        const firstPage = await document.getPage(1);
        onOpened?.();
        const embedded = await document.getMetadata().catch(() => ({ info: {}, metadata: null }));
        let printedTitle: string | undefined;
        let layout: ReturnType<typeof readFirstPageLayout> | undefined;
        let found = identifiersInText('');
        const pages: string[] = [];
        for (let i = 1; i <= Math.min(document.numPages || 1, datasetId ? 4 : 1); i++) {
            const page = i === 1 ? firstPage : await document.getPage(i).catch(() => null);
            if (!page) {
                pages.push('');
                continue;
            }
            const content = await page.getTextContent().catch(() => ({ items: [] }));
            // PDF.js follows the content stream reading order across columns. Sorting all rows by
            // height would interleave an abstract in the left column with body text on the right.
            const items = content.items.flatMap(item => 'str' in item ? [item] : []);
            // Some PDFs paint the same title twice for emphasis. The title and
            // the text used to locate the byline must see the same single copy.
            const runs = i !== 1 ? items : items.filter((item, index) => {
                const next = items[index + 1];
                return !next || !item.str.trim() || item.hasEOL || item.str !== next.str || item.fontName !== next.fontName
                    || item.width !== next.width || item.height !== next.height || !item.transform
                    || !item.transform.every((value: number, j: number) => value === next.transform?.[j]);
            });
            const text = runs.some(item => item.hasEOL)
                ? runs.map(item => item.str + (item.hasEOL ? '\n' : '')).join('')
                : textLines(runs, page.view).map(line => line.text).join('\n');
            if (i === 1) {
                printedTitle = extractPdfTitle(runs, page.view, [
                    (embedded.info as {Title?: string}).Title, embedded.metadata?.get('dc:title'),
                ]);
                const printed = readPrintedFields([beforeReferences(text).slice(0, 7999)], printedTitle);
                layout = readFirstPageLayout(runs, page.view, printed.authors || []);
                // Identity stamps may be rotated and therefore absent from the horizontal text lines.
                const raw = content.items.map(item => 'str' in item ? item.str : '').join('\n');
                found = identifiersInText(beforeReferences(raw));
            }
            const front = beforeReferences(text);
            if (front !== text) {
                if (front.trim()) pages.push(front.slice(0, 7999));
                break;
            }
            pages.push(text.slice(0, 7999));
        }

        let recognized: RecognizedPdfMetadata | undefined;
        let identificationError: string | undefined;
        if (datasetId && pages.some(page => page.trim())) {
            try {
                recognized = await recognizePdfMetadata(datasetId, pages.join('\f'));
            } catch (error) {
                identificationError = error instanceof Error ? error.message : '题录识别暂时不可用';
            }
        }
        const printed = readPrintedFields(pages, printedTitle);
        if (!datasetId) {
            const author = (embedded.info as { Author?: string }).Author || embedded.metadata?.get('dc:creator');
            const embeddedNames = Array.isArray(author) ? author : typeof author === 'string' ? author.split(/[;；]/) : [];
            const names = embeddedNames.map(name => String(name).trim()).filter(name => name && !isPdfPlatformName(name));
            if (names.length > (printed.authors?.length || 0)) printed.authors = names;
        }
        if (layout?.abstract) printed.abstract = layout.abstract;
        if (layout?.authors.length) printed.authors = layout.authors;
        let fields = recognized?.kind === 'other' ? recognized : fillMissing(recognized || printed, printed);
        // Prefer a longer byline reconstructed from the PDF when it includes
        // every model-confirmed author in printed order.
        const names = printed.authors || [];
        if (fields.kind === 'paper' && names.length > (fields.authors?.length || 0)
            && fields.authors?.every(name => names.includes(name))) fields.authors = names;
        const missing = !(fields.title && fields.authors?.length && fields.abstract && fields.venue && fields.year);
        if (datasetId && missing && fields.kind !== 'other') {
            try {
                const images = await unresolvedPageImages(document, pages, fields);
                if (images.length) {
                    const visual = await recognizePdfMetadata(datasetId, pages.join('\f'), images);
                    if (visual.kind === 'paper') fields = fillMissing(fields, visual);
                }
            } catch (error) {
                identificationError ??= error instanceof Error ? error.message : '无法识别 PDF 页面图像';
            }
        }
        const title = fields.title || '';
        const authors = fields.authors || [];
        const doi = fields.doi || (!recognized ? found.doi : undefined);
        const recognizedId = identifiersInText('arXiv:' + (fields.arxiv_id || ''));
        const arxiv = recognizedId.arxiv || (!recognized ? found.arxiv : undefined);
        const version = recognizedId.arxivVersion || (arxiv === found.arxiv ? found.arxivVersion : undefined);
        const paper: PdfPaper = {
            ...createPaperRecord({ title, authors, venue: fields.venue || '', year: fields.year || 0,
                abstract: fields.abstract || undefined, identifiers: { doi, arxiv } }, {
                source: 'local', importMethod: 'upload', arxivVersion: version,
                incomplete: !(title && authors.length && fields.venue && fields.year && fields.abstract),
            }), identityVerified: false, identificationError,
        };
        const identifier = arxiv ? `${arxiv}${version || ''}` : doi;
        if (datasetId && identifier && title) {
            try {
                const preview = await previewPaperLink(identifier, datasetId, true, false);
                const lookedTitle = preview.paper?.title || preview.title;
                // A title match confirms attachment identity. Only the PDF supplies bibliographic fields.
                paper.identityVerified = !!lookedTitle && pdfTitlesMatch(title, lookedTitle);
            } catch (error) {
                paper.identificationError ??= error instanceof Error ? error.message : '无法验证题录，请人工核对';
            }
        }
        return paper;
    } finally {
        await document.destroy();
    }
}
