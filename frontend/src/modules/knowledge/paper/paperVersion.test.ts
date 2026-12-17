import { describe, expect, it } from 'vitest';
import { libraryFixture, paperFixture } from './__tests__/fixtures';
import { indexLibrary } from './libraryIndex';
import { toCslJson } from './exportLibrary';
import { filterPapers, formatCitation, indexPaperQuery, paperLink, parseBibTeX, parseCSV, parseRIS, toBibTeX, toCSV, toRIS } from './model';
import { arxivReference, citationArxiv, citationRecord, primaryReference } from './paperVersion';

const base = '2205.14135';
const preprint = paperFixture({ id: 'FA', arxivVersion: 'v2', metadata: {
    authors: ['Tri Dao'], year: 2022, title: 'FlashAttention', venue: '', identifiers: { arxiv: base },
} });

describe('explicit arXiv editions', () => {
    const older = { ...preprint, id: 'older', arxivVersion: 'v1' };
    const unknown = { ...preprint, id: 'unknown', arxivVersion: undefined };
    const papers = [older, preprint, unknown];
    it.each(['2205.14135v2', 'Dao arXiv: 2205.14135V2', 'https://arxiv.org/pdf/2205.14135v2.pdf?download=1',
        'https://doi.org/10.48550/arXiv.2205.14135v2'])('limits %s to the requested version', term => {
        expect(filterPapers(papers, term)).toEqual([preprint]);
    });
    it('keeps the rest of the query when broadening to other editions', () => {
        const query = indexPaperQuery(papers);
        const result = query('"Tri Dao" arXiv:2205.14135v3');
        expect(result.papers).toEqual([]);
        expect(result.allVersions).toBe('"tri dao" 2205.14135');
        expect(query(result.allVersions!).papers).toEqual(papers);
        expect(arxivReference('https://arxiv.org/abs/hep-th/9901001v3')).toEqual({ base: 'hep-th/9901001', version: 'v3' });
        expect(arxivReference('https://example.org/2205.14135v2.pdf')).toBeUndefined();
    });
    it('follows only the verified primary, never the first PDF or a detached supplement', () => {
        const data = libraryFixture({ papers: [older] });
        const paper = data.papers[0];
        const primary = { ...data.attachments[0], contentRef: 'pdf', sourceProvider: 'arxiv', sourceVersion: 'v2',
            sourceUrl: 'https://arxiv.org/pdf/2205.14135v2' };
        paper.attachmentIds.push('extra');
        data.attachments = [{ ...primary, id: 'extra', isPrimary: false, sourceVersion: 'v3', contentRef: 'other' }, primary];
        const search = indexPaperQuery(data.papers, indexLibrary(data).materials);
        expect(search(base + 'v2').papers).toEqual([paper]);
        expect(search(base + 'v1').papers).toEqual([]);
        expect(search(base + 'v3').papers).toEqual([]);
        expect(citationArxiv(citationRecord(paper, primary))).toBe(base + 'v2');
        expect(paper.arxivVersion).toBe('v1');
        for (const invalid of [{ isPrimary: false }, { available: false }, { paperId: 'other' }, { id: 'detached' },
            { sourceVersion: 'v3' }, { sourceUrl: 'https://arxiv.org/pdf/2407.08608v2' }]) {
            expect(primaryReference(paper, { ...primary, ...invalid })).toBeUndefined();
        }
    });
    it('keeps edition, DOI, and key separate across bibliography exports', () => {
        const formal = paperFixture({ id: 'publication', arxivVersion: 'v2', metadata: { venue: 'Proceedings',
            identifiers: { doi: '10.1234/example', arxiv: base }, citationKeys: ['Dao2022'] } });
        expect(formatCitation(formal, 'apa')).toContain('https://doi.org/10.1234/example');
        expect(formatCitation(preprint, 'gbt')).toContain('https://arxiv.org/abs/2205.14135v2');
        expect(paperLink(preprint)).toBe('https://arxiv.org/abs/2205.14135v2');
        expect(toBibTeX([formal])).toContain('@article{Dao2022,');
        expect(toBibTeX([preprint])).toContain('@misc{');
        expect(JSON.parse(toCslJson([formal]))[0]).toMatchObject({ DOI: '10.1234/example', URL: 'https://arxiv.org/abs/2205.14135v2' });
        expect(parseBibTeX(toBibTeX([formal]), 'local')[0].metadata.citationKeys).toEqual(['Dao2022']);
        for (const read of [parseBibTeX(toBibTeX([formal]), 'local'), parseRIS(toRIS([formal]), 'local'), parseCSV(toCSV([formal], [])).papers]) {
            expect(read[0]).toMatchObject({ arxivVersion: 'v2', metadata: { identifiers: { arxiv: base, doi: '10.1234/example' } } });
        }
    });
    it('keeps citation keys stable across sorting and prevents collisions or injected records', () => {
        const record = (id: string, key: string) => paperFixture({ id, metadata: { title: id, citationKeys: [key] } });
        const entries = [record('one', 'Safe:2024'), record('two', 'safe:2024'), record('three', 'x,\n@book{injected')];
        const keys = (items: typeof entries) => new Map(parseBibTeX(toBibTeX(items), 'local').map(item =>
            [item.metadata.title, item.metadata.citationKeys![0]]));
        expect(keys(entries)).toEqual(keys([...entries].reverse()));
        expect(new Set([...keys(entries).values()].map(key => key.toLowerCase())).size).toBe(3);
        expect(toBibTeX(entries)).not.toContain('@book');
    });
});

it('round trips conference proceedings and projects publication fields to CSL', () => {
    const [paper] = parseBibTeX(`@inproceedings{Example:2025,
      title={{NLP} systems}, author={Ada Example and Bob Example},
      booktitle={Proceedings of Systems}, year={2025}, pages={11--24},
      publisher={Example Press}, address={Seattle}, month={June}}`, 'local');
    expect(paper.metadata.title).toBe('NLP systems');
    const output = toBibTeX([paper]);
    expect(output).toContain('@inproceedings{Example:2025,');
    const [restored] = parseBibTeX(output, 'local');
    expect(restored.metadata.venue).toBe('Proceedings of Systems');
    expect(restored.metadata.bibtex).toEqual(paper.metadata.bibtex);
    expect(JSON.parse(toCslJson([restored]))[0]).toMatchObject({
        type: 'paper-conference', page: '11-24', publisher: 'Example Press', 'publisher-place': 'Seattle',
    });
});
