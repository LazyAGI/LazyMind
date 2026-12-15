import { describe, expect, it } from 'vitest';
import { paperFixture, libraryFixture } from './__tests__/fixtures';
import { indexPaperQuery, paperMatchText, applyPaperEdits, assignFolders, classifyIdentifier, duplicateOf, filterPapers, formatCitation, identifiersInText, parseBibTeX, parseCSV, parseRIS, toBibTeX, toCSV, toRIS, safePaperUrl } from './model';
describe('paper bibliography and identity', () => {
    const authors = ['Alice Example', 'Bob Example', 'Chen, Dana', 'Eve Example'];
    const items = [paperFixture({ metadata: { title: 'A study', authors, year: 2024, identifiers: { doi: '10.1234/study' } } })];
    it('preserves all four authors across BibTeX, RIS and CSV', () => {
        expect(toBibTeX(items)).toContain('Alice Example and Bob Example and Chen, Dana and Eve Example');
        expect(toRIS(items).match(/^AU  - /gm)).toHaveLength(4);
        for (const papers of [parseBibTeX(toBibTeX(items), 'local'), parseRIS(toRIS(items), 'local'), parseCSV(toCSV(items, [])).papers]) {
            expect(papers[0].metadata).toMatchObject({ title: 'A study', authors, identifiers: { doi: '10.1234/study' }, year: 2024 });
        }
    });
    it('uses strong identity for duplicate detection and does not merge titles alone', () => {
        expect(duplicateOf(items, paperFixture({ id: 'copy', metadata: { identifiers: { doi: 'https://doi.org/10.1234/STUDY' } } }))?.id).toBe('paper');
        expect(duplicateOf(items, paperFixture({ id: 'different', metadata: { title: 'A study', year: 2024 } }))).toBeUndefined();
        expect(duplicateOf(items, paperFixture({ metadata: { identifiers: { doi: '10.1234/other' } } }))).toBeUndefined();
    });
    it('keeps structured authors until the edit form boundary', () => {
        const edited = applyPaperEdits(items[0], { title: 'Corrected', authors: [' : ', '：', '...', ...authors].join('；'), venue: 'Journal', year: 2025, doi: 'https://doi.org/10.1234/corrected', arxiv: '', tags: ['tag', ' '] });
        expect(edited.metadata).toMatchObject({ title: 'Corrected', authors, identifiers: { doi: '10.1234/corrected' } });
        expect(edited.tags).toEqual(['tag']);
    });
    it('searches authors, venue and tags without changing data', () => {
        const papers = [...items, paperFixture({ id: 'other', tags: ['topic'] })];
        expect(filterPapers(papers, 'alice').map(p => p.id)).toEqual(['paper']);
        expect(filterPapers(papers, 'topic').map(p => p.id)).toEqual(['other']);
    });
    it('keeps CSV organization and exports human-readable citations', () => {
        const parsed = parseCSV('题名,作者,出处,年份,DOI,arXiv,标签,文件夹\nNew paper,Alice,Journal,2024,,,RAG,Topic\n');
        const placed = assignFolders(libraryFixture({ folders: [{ id: 'topic', name: 'Topic' }] }), parsed.papers, parsed.folderNames, null);
        expect(placed.papers[0].folderId).toBe('topic');
        expect(formatCitation(items[0], 'apa')).toContain('Alice Example');
    });
    it('reuses a differently capitalized import directory only under the same parent', () => {
        const folders = [
            { id: 'left', name: 'Left' },
            { id: 'right', name: 'Right' },
            { id: 'left-topic', parentId: 'left', name: 'TOPIC' },
            { id: 'right-topic', parentId: 'right', name: 'topic' },
        ];
        const placed = assignFolders(libraryFixture({ folders }), [items[0]], ['Topic'], 'right');
        expect(placed.folders).toEqual(folders);
        expect(placed.papers[0].folderId).toBe('right-topic');
    });
    it('normalizes identifiers and rejects unsafe material links', () => {
        expect(classifyIdentifier('https://arxiv.org/pdf/1706.03762v3.pdf')).toEqual({ kind: 'arxiv', value: '1706.03762' });
        expect(identifiersInText('10.48550/arXiv.1706.03762')).toMatchObject({ doi: '10.48550/arxiv.1706.03762', arxiv: '1706.03762' });
        expect(safePaperUrl('javascript:alert(1)')).toBeUndefined();
        expect(safePaperUrl('https://user:pass@example.com')).toBeUndefined();
    });
    it.each(['https://publisher.example/paper', 'javascript:alert(1)', 'https://user:pass@example.com'])('retains only safe bibliography source URLs: %s', url => {
        const papers = [
            parseBibTeX(`@article{a, title={A study}, url={${url}}}`, 'local')[0],
            parseRIS(`TY  - JOUR\nTI  - A study\nUR  - ${url}\nER  -`, 'local')[0],
            parseCSV(`title,url\nA study,${url}`).papers[0],
        ];
        for (const paper of papers) {
            expect(paper.sourceUrl).toBe(url.startsWith('https://publisher.') ? url : undefined);
            expect(paper.source).toBe('local');
        }
    });
});

describe('paper collection lookup', () => {
    const papers = [
        paperFixture({ metadata: { title: 'Attention Is All You Need', authors: ['Ashish Vaswani'], year: 2017,
            identifiers: { arxiv: '1706.03762v7' } }, tags: ['Transformer'] }),
        paperFixture({ id: 'fa4', metadata: { title: 'FlashAttention-4: Algorithm and Kernel Pipelining Co-Design',
            authors: ['Tri Dao'], year: 2026, identifiers: { arxiv: '2603.05451', doi: '10.48550/arXiv.2603.05451' } } }),
    ];
    it.each(['attention need', 'Vaswani 2017', '2017', 'Transformer Vaswani', 'Vaswani Attention',
        'https://arxiv.org/abs/1706.03762', 'arXiv:1706.03762', 'arXiv: 1706.03762', 'DOI: 10.48550/arXiv.1706.03762', 'https://arxiv.org/pdf/1706.03762v7.pdf'])('finds %s', query => {
        expect(filterPapers(papers, query)).toEqual([papers[0]]);
    });
    it.each(['Dao 2026 FlashAttention', 'FlashAttention‑4', 'https://doi.org/10.48550/arXiv.2603.05451'])('finds %s', query => {
        expect(filterPapers(papers, query)).toEqual([papers[1]]);
    });
    it.each(['FlashAttention4', 'FlashAttention 4', 'FlashAttention-4'])('handles versioned titles in %s', query => {
        const older = paperFixture({ id: 'fa3', metadata: { title: 'FlashAttention-3', year: 2024,
            identifiers: { arxiv: '2407.08608' } } });
        expect(filterPapers([...papers, older], query)).toEqual([papers[1]]);
    });
    it.each(['Dao 2017', '1706.037620', '10.48550/arxiv.2603.054510'])('rejects %s', query => {
        expect(filterPapers(papers, query)).toEqual([]);
    });
});

describe('opt-in paper content search', () => {
    const papers = [paperFixture({
        id: 'paper', noteIds: ['n', 'foreign'],
        metadata: { authors: ['Ada'], abstract: 'Efﬁcient cache reuse' },
    })];
    const base = { paperId: 'paper', kind: 'note' as const, createdAt: '', updatedAt: '', title: '核对实验' };
    const notes = [
        { ...base, id: 'n', content: '需要复现 QKV‑投影。另见 2301.12345' },
        { ...base, id: 'foreign', paperId: 'elsewhere', content: '保密资料' },
        { ...base, id: 'detached', content: '未关联资料' },
    ];
    it('combines author, abstract and note with AND while keeping the default index small', () => {
        expect(indexPaperQuery(papers)('Ada cache').papers).toEqual([]);
        const search = indexPaperQuery(papers, notes);
        const result = search('ada CACHE qkv-投影');
        expect(result.papers).toEqual(papers);
        expect(result.excerpts(papers[0]).map(hit => hit.match)).toEqual([
            { source: 'abstract', term: 'cache' },
            { source: 'noteContent', noteId: 'n', term: 'qkv-投影' },
        ]);
        expect(search('核对实验').papers).toEqual(papers);
        expect(search('ada 复现 缺失').papers).toEqual([]);
    });
    it('requires both directions of note ownership and excludes incidental identifier mentions', () => {
        for (const q of ['保密资料', '未关联资料', '2301.12345']) {
            expect(indexPaperQuery(papers, notes)(q).papers).toEqual([]);
        }
    });
    it('preserves original letters through compatibility normalization and shortens only excerpts', () => {
        const text = 'Efﬁcient ' + 'data '.repeat(30) + 'QKV‑投影';
        expect(paperMatchText(text, 'qkv-投影', true)?.hit).toBe('QKV‑投影');
        expect(paperMatchText(text, 'qkv-投影', true)?.before.length).toBeLessThan(32);
        expect(paperMatchText(text, 'efficient')).toMatchObject({ hit: 'Efﬁcient' });
    });
});

it('finds imported aliases after editing metadata while DOI and arXiv matches stay exact', () => {
    const original = paperFixture({ metadata: {
        title: 'Study', citationKeys: ['Smith2023', 'Jones2024'],
        identifiers: { doi: '10.1234/study2', arxiv: '2501.00012', pmid: '9876543', isbn: '978-1-234' },
    } });
    const edited = applyPaperEdits(original, { title: 'Revised', authors: 'Author', year: 2025, venue: 'Journal',
        tags: [], doi: original.metadata.identifiers.doi, arxiv: original.metadata.identifiers.arxiv });
    const search = indexPaperQuery([edited]);
    for (const term of ['smith2023', 'JONES2024', '9876543', '978-1-234']) expect(search(term).papers).toEqual([edited]);
    for (const term of ['10.1234/study', '2501.0001', 'Jones202']) expect(search(term).papers).toEqual([]);
});

it('searches stored quotes with the correct note and paper but never infers an identifier from them', () => {
    const paper = paperFixture({noteIds:['n','other'],metadata:{authors:['Ada']}});
    const note = {id:'n',paperId:paper.id,title:'复核',content:'需核对',createdAt:'',updatedAt:'',kind:'note' as const,
        source:{attachmentId:'pdf',page:3,quote:'FasterMoE and 2301.12345'}};
    const search = indexPaperQuery([paper],[note,{...note,id:'other',paperId:'elsewhere',source:{...note.source,quote:'unrelated'}}]);
    expect(indexPaperQuery([paper])('FasterMoE').papers).toEqual([]);
    expect(search('Ada FasterMoE').papers).toEqual([paper]);
    expect(search('Ada FasterMoE').excerpts(paper)).toEqual([{match:{source:'noteQuote',noteId:'n',term:'fastermoe'},text:note.source.quote}]);
    expect(search('unrelated').papers).toEqual([]);
    expect(search('2301.12345').papers).toEqual([]);
});

it('uses explicit phrases for quote-only recall and prefers substantive highlights', () => {
    const paper = paperFixture({noteIds:['n'],metadata:{authors:['Ada'],abstract:'More and more papers outperform FasterMoE by a margin'}});
    const note = {id:'n', paperId:paper.id, title:'实验', content:'速率', createdAt:'', updatedAt:'', kind:'note' as const,
        source:{attachmentId:'pdf', page:15, quote:'2.10×, and FasterMoE\n by 1.30× on average. See 2301.12345'}};
    const search = indexPaperQuery([paper], [note]);
    for (const q of ['Ada “and FasterMoE by”', '"and FasterMoE by"']) {
        expect(search(q).papers).toEqual([paper]);
        expect(search(q).excerpts(paper).map(h => h.match.source)).toEqual(['noteQuote']);
        expect(indexPaperQuery([paper],[])(q).papers).toEqual([]);
    }
    expect(search('"2301.12345"').papers).toEqual([]);
    expect(search('and FasterMoE by').excerpts(paper).map(h => h.match.term)).toEqual(['and fastermoe by','fastermoe']);
    expect(paperMatchText(note.source.quote,'and fastermoe by')?.hit).toBe('and FasterMoE\n by');
});
