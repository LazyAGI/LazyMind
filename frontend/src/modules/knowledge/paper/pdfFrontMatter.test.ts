import { describe, expect, it } from 'vitest';
import { readPrintedFields } from './pdfFrontMatter';

describe('printed PDF fields without a recognition service', () => {
    it('uses the journal and issue on page two instead of the year discussed in the introduction', () => {
        const title = '从边界危机到霸权重构：科恩与霍尔的道德恐慌与媒体研究范式转换';
        const pages = [
            '从边界危机到霸权重构\n：\n科恩与霍尔的道德恐慌与媒体研究范式转换\n从边界危机到霸权重构\n：\n科恩与霍尔的道德恐慌与媒体研究范式转换\n黄典林\n内容提要\n科恩和霍尔等人的研究。\n关键词\n道德恐慌\n出版于\n1964\n年的著作',
            '新闻与传播研究\n2020\n年第\n6\n期',
        ];
        expect(readPrintedFields(pages)).toMatchObject({
            title, authors: ['黄典林'], year: 2020, venue: '新闻与传播研究', abstract: '科恩和霍尔等人的研究。',
        });
    });
    it('reads a byline below keywords and keeps an unreadable journal name empty', () => {
        expect(readPrintedFields(['《　　　》2025 年第 7 期\n理论探索\n1968 年\n［本文提要］本文聚焦越轨与大众媒介。\n［关键词］媒介社会学\n“黄金时代” 的另类叙事：\n英国媒介社会学的越轨研究与跨洋对话\n白红义　 王　 越\nDOI:10.16057/j.cnki.31-1171/g2.2025.07.001']))
            .toMatchObject({ title: '“黄金时代” 的另类叙事：英国媒介社会学的越轨研究与跨洋对话', authors: ['白红义', '王越'], abstract: '本文聚焦越轨与大众媒介。', year: 2025, venue: '' });
    });
    it('ignores the publication year and journal of a cited work beyond the references heading', () => {
        const pages = ['Some New Work\nAda Lovelace\nReferences:', 'Journal of Old Results 7 (1998)'];
        expect(readPrintedFields(pages, 'Some New Work')).toMatchObject({ year: 0, venue: '' });
    });
    it('keeps a printed issue year without treating its download watermark as the journal', () => {
        expect(readPrintedFields(['Some New Work\nAda Lovelace\n中国知网\n2025 年第 7 期'], 'Some New Work'))
            .toMatchObject({ year: 2025, venue: '' });
    });
    it('reads labelled English fields and rejects a platform on the byline', () => {
        const header = 'Journal of Machine Learning Research 12 (2011) 2825–2830\nA Test of Methods\n';
        const body = '\nAbstract: A new method.\nKeywords: inference\nReferences\n2018';
        expect(readPrintedFields([header + 'Ada Lovelace and Sam Bell' + body], 'A Test of Methods'))
            .toMatchObject({ authors: ['Ada Lovelace', 'Sam Bell'], year: 2011, venue: 'Journal of Machine Learning Research', abstract: 'A new method.' });
        expect(readPrintedFields([header + 'CNKI' + body], 'A Test of Methods').authors).toEqual([]);
    });
});
