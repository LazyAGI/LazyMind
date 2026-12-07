"""Plan and assemble agent-authored chapters from the pinned Markdown outline."""
import hashlib
import json

from lazyllm.tools.writer.utils.serialization import parse_markdown_sections, strip_heading_numbering

from .. import contracts
from ..publication import figure_catalog, split_references, validate_chart_references, validate_citations
from ..source_preparation import prepare_sources
from .common import _reference_candidates, _validate_reference_markers


class ManuscriptDraft:
    def __init__(self, inputs, rows):
        self.inputs = inputs
        outline = parse_markdown_sections(inputs['outline'])
        self.title = next((path[-1] for level, path, _, _ in outline if level == 1), inputs['topic'])
        references = {'参考文献', 'references', 'bibliography'}
        self.headings = [path[-1] for level, path, _, _ in outline if level == 2
                         and strip_heading_numbering(path[-1]).strip().casefold() not in references]
        self.rows = rows
        self.metadata = [json.loads(row.get('metadata') or '{}') for row in rows]
        if not self.headings and rows:
            self.headings = self.metadata[0]['chapter_headings']
        for index, row in enumerate(rows, 1):
            if index > len(self.headings) or row['section_id'] != index:
                raise ValueError('章节断点与当前大纲不一致')
            if 'markdown' in row and hashlib.sha256(row['markdown'].encode()).hexdigest() != row['sha256']:
                raise ValueError('已保存章节内容校验失败')

    def status(self):
        result = []
        for index, heading in enumerate(self.headings, 1):
            item = {'section_id': index, 'heading': heading, 'status': 'pending'}
            if index <= len(self.rows):
                item.update(status='completed', sha256=self.rows[index - 1]['sha256'],
                            material_id=f'draft-section:{index}')
            result.append(item)
        return {'title': self.title, 'needs_chapter_plan': not self.headings, 'chapters': result}

    def manuscript(self, extra=None):
        chapters = [row['markdown'] for row in self.rows]
        if extra is not None:
            chapters.append(extra)
        chapters.insert(0, '# ' + self.title)
        return '\n\n'.join(chapters)

    def annotations(self, incoming=None):
        # Keep the evidence used by earlier citations across retries.
        by_id = {}
        batches = [item['source_preparation'] for item in self.metadata if item.get('source_preparation')]
        if incoming is not None:
            batches.append(incoming)
        for batch in batches:
            if not isinstance(batch, list):
                raise ValueError('source_preparation 必须为材料识别结果数组')
            for entry in batch:
                if not isinstance(entry, dict) or not isinstance(entry.get('paper_id'), str):
                    raise ValueError('source_preparation 缺少有效的 paper_id')
                previous = by_id.setdefault(entry['paper_id'], entry)
                if previous != entry:
                    raise ValueError('不能替换已保存章节使用的材料识别结果')
        return list(by_id.values()) or None

    def validate_section(self, index, markdown, preparation, chapter_headings=None):
        if not self.headings:
            if (index != 1 or not isinstance(chapter_headings, list) or not chapter_headings
                    or any(not isinstance(h, str) or not h.strip() or len(h.splitlines()) != 1
                           for h in chapter_headings)):
                raise ValueError('请随首章提供由当前大纲整理出的章节标题列表 chapter_headings')
            self.headings = chapter_headings
        elif chapter_headings is not None and chapter_headings != self.headings:
            raise ValueError('章节计划与本次写作的大纲不一致')
        if type(index) is not int or not 1 <= index <= len(self.headings):
            raise ValueError('章节 ID 不属于当前大纲')
        contracts.text(markdown, 'markdown')
        if index <= len(self.rows):
            row = self.rows[index - 1]
            saved_sources = self.metadata[index - 1].get('source_preparation', [])
            if row['markdown'] != markdown or (preparation is not None and preparation != saved_sources):
                raise ValueError('已完成章节不能覆盖')
            return
        if index != len(self.rows) + 1:
            raise ValueError('请先保存大纲中的下一个待写章节')
        headings = parse_markdown_sections(markdown)
        roots = [(level, path[-1]) for level, path, _, _ in headings if level <= 2]
        if roots != [(2, self.headings[index - 1])] or not any(body for _, _, _, body in headings):
            raise ValueError('请提交包含对应二级标题和完整正文的单个章节')
        body = self.manuscript(markdown)
        if len(body) > 2_000_000:
            raise ValueError('manuscript 超过长度限制')
        papers = self.inputs.get('papers', [])
        annotations = self.annotations(preparation)
        if annotations:
            papers = prepare_sources(papers, annotations)
        if split_references(markdown)[1]:
            raise ValueError('参考文献表由服务端生成')
        _validate_reference_markers(body, _reference_candidates(papers))
        validate_citations(body, papers)
        charts = figure_catalog(self.inputs.get('charts', []), self.inputs.get('media_assets'))
        validate_chart_references(body, charts, partial=index < len(self.headings))
