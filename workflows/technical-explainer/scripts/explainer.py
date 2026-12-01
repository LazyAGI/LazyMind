"""Native workflow tools for authoring a talk in independently revisable sections."""
import hashlib
import html
import json
import os
from pathlib import Path
import re
import tempfile

from bs4 import BeautifulSoup, Tag


_CJK = re.compile(r'[\u3400-\u9fff\u3040-\u30ff\uac00-\ud7af]')
_WORD = re.compile(r'[^\W_]+', re.UNICODE)
_BASE_CSS = """
:root{color-scheme:light dark;font:18px/1.65 system-ui,sans-serif}
body{max-width:76ch;margin:0 auto;padding:clamp(1rem,4vw,3rem)}
section{margin:3rem 0} img,svg,video{max-width:100%;height:auto}
pre{overflow:auto} details{margin:.8rem 0} summary{cursor:pointer}
*,*::before,*::after{box-sizing:border-box} main,section,figure{min-width:0}
body{overflow-wrap:anywhere} figure{margin-inline:0} :focus-visible{outline:3px solid currentColor;outline-offset:3px}
button,input,select{max-width:100%;font:inherit} table{border-collapse:collapse}
@media(max-width:540px){body{padding:1rem} table,pre{display:block;max-width:100%;overflow-x:auto}}
@media(prefers-reduced-motion:reduce){*,*::before,*::after{animation-duration:.01ms!important;scroll-behavior:auto!important}}
"""
_CSP = ("default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; "
        "img-src data:; font-src data:; media-src data:; base-uri 'none'; form-action 'none'")


def _context():
    from lazymind.chat.engine.subagent.context import require_context
    return require_context()


def _folder():
    ctx = _context()
    attempt = hashlib.sha256(ctx.task_id.encode()).hexdigest()
    path = Path(ctx.workspace_path) / 'technical-explainer' / attempt
    path.mkdir(parents=True, exist_ok=True)
    return path


def _target():
    value = _context().params.get('remote_inputs', {}).get('duration_minutes', 15)
    if not re.fullmatch(r'[1-9][0-9]*', str(value).strip()):
        raise ValueError('目标时长必须是按分钟计的正整数。')
    return int(value)


def _source_lines():
    inputs = _context().params.get('remote_inputs', {})
    text = inputs.get('source_text')
    if isinstance(text, dict):
        text = text.get('text')
    file_input = inputs.get('approved_script') or (inputs.get('source_file') if not text else None)
    if file_input:
        path = Path(file_input).resolve(strict=True)
        if not path.is_relative_to(Path(_context().workspace_path).resolve()):
            raise ValueError('原稿文件不在本次工作区。')
        try:
            text = path.read_text(encoding='utf-8-sig')
        except UnicodeDecodeError as exc:
            raise ValueError('逐字绑定需要可读的 UTF-8 正文或文本文件。') from exc
    if not isinstance(text, str) or not text.strip():
        raise ValueError('本次没有绑定文本原稿。自由创作的分镜不需要讲稿行号。')
    return text.splitlines()


def inspect_source_lines(first: int = 1, count: int = 50) -> dict:
    """Read numbered previews of the bound original script. Use these numbers for narration_start/end."""
    lines = _source_lines()
    if first < 1 or count < 1 or count > 100:
        raise ValueError('行号从 1 开始，每次可读取 1 至 100 行。')
    return {'total_lines': len(lines), 'lines': [
        {'line': i, 'preview': lines[i - 1][:160]} for i in range(first, min(first + count, len(lines) + 1))
    ]}


def _manuscript_scenes(lines):
    headings = []
    for index, line in enumerate(lines):
        match = re.match(r'^ {0,3}(#{1,6})\s+(.+?)\s*$', line)
        if match:
            headings.append((index, len(match[1]), match[2]))
    if not headings:
        raise ValueError('定稿请按 Markdown 同级标题分段，每个标题下面放本段口述原文。')
    level = min(depth for _, depth, _ in headings)
    if sum(depth == level for _, depth, _ in headings) == 1 and any(depth == level+1 for _, depth, _ in headings):
        level += 1
    indexed = [(index, title) for index, depth, title in headings if depth == level]
    sections = []
    for pos, (index, title) in enumerate(indexed):
        end = indexed[pos + 1][0] if pos + 1 < len(indexed) else len(lines)
        if not any(line.strip() for line in lines[index + 1:end]):
            raise ValueError(f'定稿「{title}」缺少本段口述。')
        sections.append({'title': title, 'narration_start': index + 2, 'narration_end': end})
    return sections


def get_manuscript_outline() -> dict:
    """Return each approved heading and a short sample, without copying the entire narration into the planning round."""
    lines = _source_lines()
    sections = _manuscript_scenes(lines)
    return {'sections': [
        {'position': index, 'title': scene['title'], 'opening': lines[scene['narration_start'] - 1][:70]}
        for index, scene in enumerate(sections, 1)
    ]}


def write_storyboard_scene(position: int, title: str, question: str, visual: str, check: str,
                           narration_start: int = 0, narration_end: int = 0) -> dict:
    """Record or revise ONE scene before publishing. Use one short sentence per field. Line numbers are only for selected quotes."""
    if position < 1 or not all(value.strip() for value in (title, question, visual, check)):
        raise ValueError('请提供正整数段号和本场标题、问题、画面、检验。')
    scene = {'title': title, 'question': question, 'visual': visual, 'check': check}
    if narration_start or narration_end:
        scene.update(narration_start=narration_start, narration_end=narration_end)
    folder = _folder()
    with tempfile.NamedTemporaryFile(mode='w', encoding='utf-8', dir=folder, delete=False) as stream:
        json.dump(scene, stream, ensure_ascii=False)
    os.replace(stream.name, folder / f'storyboard-{position}.json')
    return {'recorded_scene': position}


def publish_storyboard(scene_count: int, preserve_source_sections: bool = False) -> dict:
    """Publish the previously recorded positions 1..scene_count. Approved files keep their titles and exact text automatically."""
    folder = _folder()
    scenes = []
    for position in range(1, scene_count + 1):
        path = folder / f'storyboard-{position}.json'
        if not path.is_file():
            raise ValueError(f'请先用 write_storyboard_scene 保存分镜 {position}。')
        scenes.append(json.loads(path.read_text(encoding='utf-8')))
    if not scenes:
        raise ValueError('至少需要一个教学分镜。')
    cleaned = []
    previous_end = 0
    verbatim = bool(_context().params.get('remote_inputs', {}).get('approved_script') or preserve_source_sections)
    fixed = _manuscript_scenes(_source_lines()) if verbatim else []
    if fixed and len(fixed) != len(scenes):
        raise ValueError(f'已定稿的讲解共有 {len(fixed)} 段，分镜需要逐段对应。')
    for position, scene in enumerate(scenes, 1):
        if not isinstance(scene, dict):
            raise ValueError(f'第 {position} 个分镜必须是对象。')
        item = {}
        for key in ('title', 'question', 'visual', 'check'):
            value = scene.get(key)
            if not isinstance(value, str) or not value.strip():
                raise ValueError(f'分镜 {position} 缺少 {key}。')
            item[key] = value.strip()
        if fixed:
            source = fixed[position - 1]
            item.update(source)
            cleaned.append(item)
            continue
        start, end = scene.get('narration_start'), scene.get('narration_end')
        if start is not None or end is not None:
            lines = _source_lines()
            if type(start) is not int or type(end) is not int or not previous_end < start <= end <= len(lines):
                raise ValueError(f'分镜 {position} 的讲稿行号越界、逆序或重叠。')
            if not any(x.strip() for x in lines[start - 1:end]):
                raise ValueError(f'分镜 {position} 绑定了空讲稿。')
            previous_end = end
            item.update(narration_start=start, narration_end=end)
        cleaned.append(item)
    _publish('storyboard', {'scenes': cleaned, 'verbatim': verbatim}, 'json')
    return {'scenes_published': len(cleaned)}


def _bound_board():
    board = _context().params.get('remote_inputs', {}).get('storyboard')
    if board is None:
        return {}
    if isinstance(board, str):
        board = json.loads(board)
    if 'data' in board:
        board = board['data']
    return board


def read_scene_manuscript(position: int) -> dict:
    """Read the exact spoken text and visual brief for one bound scene before creating its teaching visual."""
    scenes = _bound_board().get('scenes', [])
    if not 1 <= position <= len(scenes):
        raise ValueError('段号超出固定教学分镜。')
    scene = scenes[position - 1]
    text = ''
    if 'narration_start' in scene:
        text = '\n'.join(_source_lines()[scene['narration_start'] - 1:scene['narration_end']]).strip()
    return {'scene': scene, 'narration': text}


def _section_notes(section):
    if not section.find(['h2', 'h3']):
        raise ValueError('每段需要可见的小标题。')
    notes = section.select('[data-speaker-notes]')
    if len(notes) != 1 or notes[0].name not in ('aside', 'details'):
        raise ValueError('每段需要一个独立的 aside/details data-speaker-notes，全段实际口述放在其中。')
    for source in section.select('[data-source]'):
        if not source.get_text(' ', strip=True):
            raise ValueError('引用的 data-source 需要原文位置或短引文。')
    # Exclude presentation controls from the spoken script.
    for tag in notes[0].find_all(['summary', 'script', 'style']):
        tag.decompose()
    text = notes[0].get_text(' ', strip=True)
    if not text:
        raise ValueError('讲者备注没有实际口述内容。')
    return text


def _section_root(markup):
    document = BeautifulSoup(markup, 'html.parser')
    roots = [node for node in document.contents if isinstance(node, Tag) or str(node).strip()]
    if len(roots) != 1 or getattr(roots[0], 'name', '') != 'section':
        raise ValueError('每次提交一个完整的 section 元素。')
    return roots[0]


def _validate_visuals(section):
    for image in section.find_all('img'):
        if 'alt' not in image.attrs:
            raise ValueError('img 需要 alt 文本；装饰图可用空 alt。')
    for svg in section.find_all('svg'):
        if svg.get('aria-hidden') == 'true':
            continue
        if not (svg.get('aria-label') or svg.get('aria-labelledby') or svg.find('title')):
            raise ValueError('教学 SVG 需要 title 或 aria-label 等可读名称。')
        if not (svg.get('viewbox') or svg.get('viewBox')):
            raise ValueError('教学 SVG 需要 viewBox 以按屏宽缩放。')
    for resource in section.select('[src],link[href],image[href],use[href]'):
        ref = str(resource.get('src') or resource.get('href') or '').strip()
        if ref and not ref.startswith(('#', 'data:')):
            raise ValueError('所有教学资源必须内联以供离线打开。')
    for control in section.select('input:not([type=hidden]),select,textarea'):
        if not (control.get('aria-label') or control.get('aria-labelledby') or control.get('title')
                or control.find_parent('label') or (control.get('id') and section.find('label', attrs={'for': control['id']}))
                or (control.get('type') in ('button', 'submit', 'reset') and control.get('value'))):
            raise ValueError('交互控件需要相邻的 label、aria-label 或 aria-labelledby。')


def _estimated_minutes(text):
    return len(_CJK.findall(text)) / 250 + len(_WORD.findall(_CJK.sub(' ', text))) / 150


def _check(markup, target):
    soup = BeautifulSoup(markup, 'html.parser')
    sections = soup.select('main > section')
    if soup.title is None or not sections:
        raise ValueError('讲解缺少标题或正文段落。')
    seen = set()
    for position, section in enumerate(sections, 1):
        _validate_visuals(section)
        for tag in section.select('[id]'):
            if tag['id'] in seen:
                raise ValueError(f'第 {position} 段存在重复的 id：{tag["id"]}，请给控件和图形指定唯一 id。')
            seen.add(tag['id'])
    minutes = [_estimated_minutes(_section_notes(section)) for section in sections]
    total = sum(minutes)
    if not target * .90 <= total <= target * 1.10:
        raise ValueError(f'目标 {target} 分钟，实际备注文字量估算 {total:.2f} 分钟；'
                         f'各段估算 {[round(n, 2) for n in minutes]}。请修改相应段落再组装。')
    return {'method': 'text_estimate', 'target_minutes': target, 'estimated_minutes': round(total, 2),
            'section_minutes': [round(n, 2) for n in minutes],
            'cjk_characters_per_minute': 250, 'words_per_minute': 150,
            'note': '按实际讲者备注估算，未计演示停顿；尚无音轨或真人试讲计时。'}


def write_talk_section(position: int, section_html: str) -> dict:
    """Write or replace one 1-based section with a heading and spoken notes. Sources are optional."""
    if position < 1:
        raise ValueError('段号从 1 开始。')
    root = _section_root(section_html)
    _validate_visuals(root)
    board = _bound_board()
    scenes = board.get('scenes', [])
    if scenes:
        if position > len(scenes):
            raise ValueError('段号超出固定教学分镜。')
        scene = scenes[position - 1]
        heading = root.find(['h2', 'h3'])
        if heading is None:
            raise ValueError('每段需要一个可见标题。')
        heading.string = scene['title']
        if 'narration_start' in scene:
            notes_node = root.select_one('[data-speaker-notes]')
            if notes_node is None:
                raise ValueError('需要有 data-speaker-notes 的讲者备注。')
            if board.get('verbatim'):
                notes_node.clear()
                if notes_node.name == 'details':
                    summary = BeautifulSoup('', 'html.parser').new_tag('summary')
                    summary.string = '讲者备注'
                    notes_node.append(summary)
            source = _source_lines()[scene['narration_start'] - 1:scene['narration_end']]
            for line in reversed([line for line in source if line.strip()]):
                paragraph = BeautifulSoup('', 'html.parser').new_tag('p')
                paragraph.string = line
                summary = notes_node.find('summary', recursive=False)
                if summary:
                    summary.insert_after(paragraph)
                else:
                    notes_node.insert(0, paragraph)
        section_html = str(root)
    notes = _section_notes(root)
    folder = _folder()
    with tempfile.NamedTemporaryFile(mode='w', encoding='utf-8', dir=folder, delete=False) as stream:
        stream.write(section_html)
    os.replace(stream.name, folder / f'section-{position}.html')
    return {'position': position, 'estimated_minutes': round(_estimated_minutes(notes), 2)}


def _publish(key, value, kind):
    from lazymind.chat.engine.subagent.tools import _save_artifact
    _save_artifact(key, value, kind, internal_publish=True)


def assemble_talk_html(title: str, section_count: int, css: str = '', language: str = 'zh-CN') -> dict:
    """Assemble positions 1..section_count, check the spoken notes against the bound duration and publish draft_html."""
    if not title.strip() or section_count < 1:
        raise ValueError('需要标题和至少一段讲解。')
    scenes = _bound_board().get('scenes', [])
    if scenes and section_count != len(scenes):
        raise ValueError(f'固定教学分镜有 {len(scenes)} 段，请逐段完成后交付。')
    if '</' in css:
        raise ValueError('css 参数只接受样式规则，不接受结束标签。')
    folder = _folder()
    content = []
    for index in range(1, section_count + 1):
        path = folder / f'section-{index}.html'
        if not path.is_file():
            raise ValueError(f'尚未写入第 {index} 段，请先调用 write_talk_section。')
        content.append(path.read_text(encoding='utf-8'))
    escaped_title = html.escape(title)
    markup = (f'<!doctype html><html lang="{html.escape(language, quote=True)}"><head><meta charset="utf-8">'
              f'<meta http-equiv="Content-Security-Policy" content="{_CSP}">'
              '<meta name="viewport" content="width=device-width,initial-scale=1">'
              f'<title>{escaped_title}</title><style>{_BASE_CSS}\n{css}</style></head>'
              f'<body><header><h1>{escaped_title}</h1></header><main>' + '\n'.join(content)
              + '</main></body></html>')
    report = _check(markup, _target())
    path = folder / 'technical-explainer.html'
    path.write_text(markup, encoding='utf-8')
    _publish('draft_html', str(path), 'file')
    return report


def deliver_talk_html() -> dict:
    """Check the exact bound HTML file and publish the downloadable file and an estimate, never a rehearsal claim."""
    ctx = _context()
    path = Path(ctx.params['remote_inputs']['draft_html']).resolve(strict=True)
    if not path.is_relative_to(Path(ctx.workspace_path).resolve()):
        raise ValueError('HTML 草稿不在本次工作区。')
    raw = path.read_bytes()
    markup = raw.decode('utf-8')
    report = _check(markup, _target())
    board = _bound_board()
    if ctx.params.get('remote_inputs', {}).get('approved_script') or board.get('verbatim'):
        sections = BeautifulSoup(markup, 'html.parser').select('main > section')
        lines = _source_lines()
        fixed = _manuscript_scenes(lines)
        if len(sections) != len(fixed):
            raise ValueError('定稿与导出段落数不匹配。')
        for section, scene in zip(sections, fixed):
            heading = section.find(['h2', 'h3'])
            spoken = ' '.join(x.strip() for x in lines[scene['narration_start']-1:scene['narration_end']] if x.strip())
            if heading is None or heading.get_text(strip=True) != scene['title'] or _section_notes(section) != spoken:
                raise ValueError(f'定稿标题或逐字讲稿与导出内容不匹配：{scene["title"]}')
        report['verified_manuscript_sections'] = len(fixed)
    report['sha256'] = hashlib.sha256(raw).hexdigest()
    final = _folder() / 'technical-explainer.html'
    final.write_bytes(raw)
    _publish('explainer_html', str(final), 'file')
    _publish('duration_check', report, 'json')
    return report
