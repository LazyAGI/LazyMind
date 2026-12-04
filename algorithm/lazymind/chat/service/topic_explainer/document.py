"""Editable, conversation-scoped explanation documents."""
from html import escape
import json
import os
from pathlib import Path
import re
from tempfile import NamedTemporaryFile

from filelock import FileLock
from lazyllm.tools import fc_register
from lazyllm.tools.agent import ToolExecutionError

from lazymind.config import config

from .math_rendering import render_math
from .reading import (
    ReadableText, outline, navigation, READER_CSS, READER_JS, serialized_text_window as _text_window,
)


_CSP = ("default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; "
        "img-src data:; font-src data:; media-src data:; base-uri 'none'; form-action 'none'")


_BASE_STYLES = """
@layer lazymind-defaults {
    :where(*, *::before, *::after) { box-sizing: border-box; }
    :where(body) {
        margin: 0; color: #243247; background: #fff;
        font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif;
        font-size: 17px; line-height: 1.8;
    }
    :where(body > main) { padding-block: 2.5rem 5rem; }
    :where(main h1, main h2, main h3, main h4, main h5, main h6) {
        color: #152238; line-height: 1.35; font-weight: 650;
        margin-block: 2em 0.75em; text-wrap: balance;
    }
    :where(main h1) { font-size: 2.25rem; margin-block-start: 0; }
    :where(main h2) { font-size: 1.65rem; }
    :where(main h3) { font-size: 1.3rem; }
    :where(main h4) { font-size: 1.12rem; }
    :where(main h5, main h6) { font-size: 1rem; }
    :where(main p, main ul, main ol, main dl) { margin-block: 0 1.1em; }
    :where(main ul, main ol) { padding-inline-start: 1.6em; }
    :where(main li + li) { margin-block-start: 0.4em; }
    :where(main li > ul, main li > ol) { margin-block: 0.4em 0; }
    :where(main dt) { font-weight: 650; }
    :where(main dd) { margin-inline-start: 1.6em; margin-block-end: 0.8em; }
    :where(main a) { color: #175ea8; text-underline-offset: 0.18em; }
    :where(main a:focus-visible, main summary:focus-visible) {
        outline: 2px solid #175ea8; outline-offset: 4px;
    }
    :where(main blockquote) {
        margin: 1.5em 0; padding: 0.25em 1.25em;
        border-inline-start: 3px solid #aabbd0; color: #4b5b70;
    }
    :where(main figure) { margin: 1.75em 0; }
    :where(main figcaption, main caption) {
        color: #526278; font-size: 0.875rem; line-height: 1.6;
        text-align: start; padding-block: 0.6em;
    }
    :where(main table) { border-collapse: collapse; margin-block: 1.5em; inline-size: 100%; }
    :where(main th, main td) {
        text-align: start; vertical-align: top; padding: 0.65em 0.85em;
        border-block-end: 1px solid #dce3eb;
    }
    :where(main th) { font-weight: 650; background: #f3f6fa; }
    :where(main code, main pre, main kbd, main samp) {
        font-family: ui-monospace, "SFMono-Regular", Consolas, monospace; font-size: 0.9em;
    }
    :where(main :not(pre) > code, main kbd) { background: #f0f3f7; padding: 0.12em 0.3em; border-radius: 3px; }
    :where(main pre) {
        margin-block: 1.5em; padding: 1em 1.25em; line-height: 1.6;
        overflow-x: auto; background: #f3f6fa; border-radius: 6px;
    }
    :where(main pre > code) { font-size: inherit; }
    :where(main details) {
        margin-block: 1.25em; padding-block: 0.85em;
        border-block: 1px solid #dce3eb;
    }
    :where(main summary) { cursor: pointer; font-weight: 650; }
    :where(main details[open] > summary) { margin-block-end: 0.85em; }
    :where(main hr) { border: 0; border-block-start: 1px solid #dce3eb; margin-block: 2em; }
    :where(body > main) { max-inline-size: 68rem; margin-inline: auto; padding-inline: clamp(1rem, 3vw, 2rem); }
    :where(img, svg, video, canvas) { max-inline-size: 100%; }
    :where(img, video) { block-size: auto; }
    :where(math[display="block"]) { overflow-x: auto; padding-block: 0.5rem; margin-block: 1rem; }
}
""".strip()


class DocumentStore:
    def __init__(self, root=None):
        self.root = Path(root) if root is not None else Path(config['shared_upload_dir']) / 'tmp' / 'users'

    def path(self, owner, conversation):
        for value in (owner, conversation):
            if not value or not re.fullmatch(r'[a-zA-Z0-9_@.-]+', value) or value in ('.', '..'):
                raise ValueError('An authenticated owner and conversation are required.')
        legacy = self.root / owner / 'knowledge-explainer' / conversation / 'document.json'
        if legacy.is_file():
            return legacy
        return self.root / owner / 'topic-explainer' / conversation / 'document.json'

    @staticmethod
    def read(path):
        try:
            return json.loads(path.read_text(encoding='utf-8'))
        except FileNotFoundError:
            return {'version': 0, 'plan': '', 'sections': {}, 'published': None}

    def update(self, path, state, **changes):
        path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        with FileLock(str(path.with_suffix('.lock')), timeout=10):
            if self.read(path)['version'] != state['version']:
                raise ToolExecutionError('The document was updated by another turn. Retry with the latest draft.')
            next_state = {**state, **changes, 'version': state['version'] + 1}
            temporary = None
            try:
                with NamedTemporaryFile('w', dir=path.parent, encoding='utf-8', delete=False) as stream:
                    temporary = Path(stream.name)
                    json.dump(next_state, stream, ensure_ascii=False)
                    stream.flush()
                    os.fsync(stream.fileno())
                os.replace(temporary, path)
            finally:
                if temporary is not None:
                    temporary.unlink(missing_ok=True)
            return next_state


class Document:
    def __init__(self, store, owner, conversation):
        self.store = store
        self.path = store.path(owner, conversation)
        self.state = store.read(self.path)
        self.changed = False
        self.pending = None

    def _save(self, **changes):
        if any(self.state.get(key) != value for key, value in changes.items()):
            self.state = self.store.update(self.path, self.state, **changes)
            self.pending = None
            self.changed = True

    def write(self, key, html, before='', notes=None):
        key, html = key.strip(), html.strip()
        if (not key or len(key) > 128 or not html):
            raise ToolExecutionError('Provide a short section key and a nonempty HTML fragment.')
        sections = dict(self.state['sections'])
        if before and (before not in sections or before == key):
            raise ToolExecutionError('Insert before a different, existing section key.')
        if before:
            sections.pop(key, None)
            ordered = {}
            for current_key, fragment in sections.items():
                if current_key == before:
                    ordered[key] = html
                ordered[current_key] = fragment
            sections = ordered
        else:
            sections[key] = html
        # Dict equality ignores order, but order matters for section placement.
        if list(sections.items()) != list(self.state['sections'].items()):
            self.state = self.store.update(self.path, self.state, sections=sections)
            self.pending = None
            self.changed = True
        if notes is not None:
            self._save(notes={**self.state.get('notes', {}), key: notes.strip()})
        return {'section': key, 'sections': list(sections)}

    def inspect(self, section_key='', include_style=False, view='outline', offset=0):
        view = view or 'outline'
        if view not in ('outline', 'reading', 'notes', 'style'):
            raise ToolExecutionError('Choose outline, reading, notes or style view.')
        if view == 'style':
            field = section_key or 'css'
            if field not in ('css', 'javascript'):
                raise ToolExecutionError('For style view, use section_key=css or javascript.')
            content, next_offset = _text_window((self.state['published'] or {}).get(field, ''), offset)
            return {field: content, 'next_offset': next_offset}
        if view == 'reading':
            fragments = self.state['sections']
            if section_key:
                if section_key not in fragments:
                    raise ToolExecutionError('Unknown section key.')
                fragments = {section_key: fragments[section_key]}
            text = '\n\n'.join(ReadableText(fragment).text for fragment in fragments.values())
            start = max(0, offset)
            content, next_offset = _text_window(text, start)
            return {'text': content, 'total_chars': len(text), 'offset': start, 'next_offset': next_offset}
        if section_key:
            try:
                html = self.state['sections'][section_key]
                notes = self.state.get('notes', {}).get(section_key, '')
                if view == 'notes':
                    content, next_offset = _text_window(notes, offset)
                    return {'section': section_key, 'notes': content, 'next_offset': next_offset}
                content, next_offset = _text_window(html, offset)
                note_content, note_next = _text_window(notes, budget=2048)
                return {'section': section_key, 'html': content, 'next_offset': next_offset,
                        'notes': note_content, 'notes_next_offset': note_next}
            except KeyError as exc:
                raise ToolExecutionError('Unknown section key.') from exc
        if view == 'notes':
            raise ToolExecutionError('Specify a section_key to read its private notes.')
        published = self.state['published'] or {}
        result = {'plan': self.state['plan'], 'sections': list(self.state['sections']),
                  'outline': outline(self.state['sections']),
                  'published_version': published.get('version'), 'published_title': published.get('title'),
                  'published_language': published.get('language')}
        if include_style:
            continuations = {}
            for field in ('css', 'javascript'):
                result[field], continuations[field] = _text_window(published.get(field, ''), budget=3072)
            result['style_next_offsets'] = continuations
            result['style_hint'] = 'Continue each field with view=style, section_key=css or javascript, offset=next.'
        return result

    def publish(self, title, language, css=None, javascript=None):
        title = title.strip()
        if not title or not self.state['sections']:
            raise ToolExecutionError('Provide a title and write at least one section.')
        published = self.state['published'] or {}
        css = published.get('css', '') if css is None else css
        javascript = published.get('javascript', '') if javascript is None else javascript
        if re.search(r'</style[\s/>]', css, re.I) or re.search(r'</script[\s/>]', javascript, re.I):
            raise ToolExecutionError('Shared CSS and JavaScript must omit their enclosing element tags.')
        items = outline(self.state['sections'])
        sections = ''.join(
            f'<section id="{item["anchor"]}" data-section-key="{escape(item["key"], quote=True)}">'
            f'{render_math(self.state["sections"][item["key"]], item["key"])}</section>' for item in items
        )
        self.pending = {
            'version': published.get('version', 0) + 1,
            'title': title, 'language': language, 'css': css, 'javascript': javascript,
            'html': (
                f'<!doctype html><html lang="{escape(language, quote=True)}" data-lazymind-topic-explainer>'
                '<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">'
                f'<meta http-equiv="Content-Security-Policy" content="{_CSP}">'
                f'<title>{escape(title)}</title><style>{_BASE_STYLES}</style><style>{css}</style>'
                f'<style>{READER_CSS}</style></head><body>{navigation(items, language, sections)}'
                f'<main>{sections}</main><script>{READER_JS}</script><script>{javascript}</script></body></html>'
            ),
        }
        return 'Publication prepared.'

    def commit(self):
        if self.pending is None:
            return None
        self.state = self.store.update(self.path, self.state, published=self.pending)
        self.pending = None
        return self.state['published']['html']

    def tools(self):
        @fc_register(host_file='NONE', exclusive=True)
        def save_plan(plan: str) -> str:
            """Save or revise the reasoning and design plan for this document. Optional before writing."""
            self._save(plan=plan.strip())
            return 'Plan saved.'

        @fc_register(host_file='NONE', exclusive=True)
        def write_section(key: str, html: str, before: str = '', notes: str | None = None) -> dict:
            """Add or replace a section by key, with literal HTML including inline SVG and optional interaction.

            New sections append by default. Pass an existing different key in before to insert or move a section.
            Supply only the inner HTML. The publisher wraps each fragment in
            <body><main><section data-section-key="KEY">…</section></main></body>.
            All saved fragments become sibling sections in the same main.
            Target the wrapper with body > main > section[data-section-key] and select individual sections by key.
            Give the section a meaningful h1 or h2 heading; the publisher builds reading navigation from it.
            Put source locators, checks and authoring decisions in notes, not in the reader's prose.
            Notes are saved privately and are never included in the published HTML. Null preserves prior notes.
            """
            return self.write(key, html, before, notes)

        @fc_register(host_file='NONE', exclusive=True)
        def remove_section(key: str) -> str:
            """Remove a section by key from the editable draft."""
            sections = dict(self.state['sections'])
            if key not in sections:
                raise ToolExecutionError('Unknown section key.')
            del sections[key]
            notes = dict(self.state.get('notes', {}))
            notes.pop(key, None)
            self._save(sections=sections, notes=notes)
            return 'Section removed.'

        @fc_register(host_file='NONE', exclusive=True)
        def inspect_document(section_key: str = '', include_style: bool = False,
                             view: str = 'outline', offset: int = 0) -> dict:
            """Review the ordered draft section keys and plan, or retrieve one section's editable HTML.

            Use view=reading to read the ordered article as prose, without markup or private notes.
            Follow next_offset to read the rest when long. Check transitions and unexplained concepts across sections.
            The default outline view returns actual headings; a section key returns its HTML and private notes.
            Follow next_offset for complete HTML before editing. For longer private notes, use view=notes with
            the section_key and follow next_offset. Reading/HTML windows fit the runtime tool-result byte budget.
            Set include_style for saved style previews. Follow style_next_offsets with view=style,
            section_key=css or javascript and offset to retrieve the complete field before changing it.
            """
            return self.inspect(section_key, include_style, view, offset)

        @fc_register(host_file='NONE', exclusive=True)
        def publish_html(title: str, language: str, css: str | None = None, javascript: str | None = None) -> str:
            """Finish the standalone explanation. Provide language tag and optional shared CSS and JavaScript.

            The publisher provides contents, current chapter and progress. Do not author a competing navigation.
            Read through the complete draft with inspect_document(view=reading) before publishing substantial work.
            The publisher puts all saved fragments in one <main> directly under <body>.
            Each fragment has its own wrapper. Use body > main > section[data-section-key] for section styling.
            Shared CSS can override the default main width, side padding and responsive media sizing.
            Omit CSS or JavaScript, or pass null, to keep the corresponding last published value.
            Pass an empty string to clear it. If changed, pass the full replacement, which can be based on
            the value returned by inspect_document(include_style=True).
            The preview is isolated and self-contained, with no remote requests.
            """
            return self.publish(title, language, css, javascript)

        return [save_plan, write_section, remove_section, inspect_document, publish_html]
