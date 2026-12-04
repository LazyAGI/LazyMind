"""Deterministic reading aids; the author retains control of the explanation itself."""
import json
import re

from html import escape
from html.parser import HTMLParser

from bs4 import BeautifulSoup, Comment, Doctype, NavigableString


WORK_SOURCE_WINDOW_BYTES = 32 * 1024
_PROSE_BLOCKS = frozenset('article aside blockquote br caption dd details div dl dt figcaption figure '
                          'h1 h2 h3 h4 h5 h6 header li ol p section summary svg table text title desc tr ul'.split())
_PROSE_WHITESPACE = re.compile(r'\s+')


def html_prose(root, heading_entries):
    """Keep inline markup in its paragraph and map headings to this same text stream."""
    lines, parts = [], []
    position = 1

    def emit(text):
        nonlocal position
        if text:
            lines.append(text)
            position += len(text) + 1

    def flush():
        emit(_PROSE_WHITESPACE.sub(' ', ''.join(parts)).strip())
        parts.clear()

    def visit(node):
        if isinstance(node, NavigableString):
            if not isinstance(node, (Comment, Doctype)):
                parts.append(str(node))
            return
        tag = node.name
        if tag in _PROSE_BLOCKS or tag == 'pre':
            flush()
        if entry := heading_entries.get(id(node)):
            entry['offset'] = position
        if tag == 'pre':
            emit(node.get_text().strip('\n'))
            return
        if tag == 'math':
            tex = node.find('annotation', attrs={'encoding': 'application/x-tex'})
            parts.append(r'\(' + tex.get_text() + r'\)' if tex else str(node))
            return
        if tag in ('sub', 'sup'):
            operator = '_' if tag == 'sub' else '^'
            parts.append(f'{operator}{{{node.get_text()}}}')
            return
        if tag in ('th', 'td') and node.find_previous_sibling(['td', 'th']):
            parts.append(' | ')
        for child in node.children:
            visit(child)
        if tag in _PROSE_BLOCKS:
            flush()

    visit(root)
    flush()
    return '\n'.join(lines)


def serialized_text_window(text, offset=0, budget=10 * 1024):
    # Budget serialized UTF-8 bytes, including escaped TeX/HTML, not characters.
    start = max(0, offset)
    low, high = 0, min(len(text) - start, budget)
    while low < high:
        middle = (low + high + 1) // 2
        size = len(json.dumps(text[start:start + middle], ensure_ascii=False).encode('utf-8'))
        if size <= budget:
            low = middle
        else:
            high = middle - 1
    end = start + max(0, low)
    return text[start:end], end if end < len(text) else None


class ReadableText(HTMLParser):
    def __init__(self, html):
        super().__init__(convert_charrefs=True)
        self.parts, self.headings = [], []
        self.hidden = 0
        self.heading = None
        self.feed(html)

    def handle_starttag(self, tag, attrs):
        if tag in ('script', 'style'):
            self.hidden += 1
        if self.hidden:
            return
        if tag in ('h1', 'h2', 'h3'):
            self.heading = (tag, [])
        if tag in ('p', 'div', 'section', 'li', 'h1', 'h2', 'h3', 'figcaption', 'tr', 'br',
                   'svg', 'title', 'desc', 'text'):
            self.parts.append('\n')

    def handle_endtag(self, tag):
        if tag in ('script', 'style'):
            self.hidden = max(0, self.hidden - 1)
        if self.hidden:
            return
        if self.heading and tag == self.heading[0]:
            self.headings.append((tag, ' '.join(''.join(self.heading[1]).split())))
            self.heading = None
        if tag in ('p', 'div', 'section', 'li', 'h1', 'h2', 'h3', 'figcaption', 'tr', 'svg', 'title', 'desc', 'text'):
            self.parts.append('\n')
        elif tag in ('td', 'th'):
            self.parts.append(' | ')

    def handle_data(self, data):
        if not self.hidden:
            self.parts.append(data)
            if self.heading:
                self.heading[1].append(data)

    @property
    def text(self):
        return '\n'.join(line.strip() for line in ''.join(self.parts).splitlines() if line.strip())


def outline(sections):
    result = []
    for index, (key, fragment) in enumerate(sections.items(), 1):
        parsed = ReadableText(fragment)
        heading = next((text for tag, text in parsed.headings if tag == 'h2' and text),
                       next((text for tag, text in parsed.headings if tag == 'h1' and text), key))
        result.append({'key': key, 'title': heading, 'anchor': f'lm-chapter-{index}'})
    return result


def reading_estimate(article, chinese):
    # Count body prose once. Exclude controls, hidden content and alternative math annotations.
    body = BeautifulSoup(str(article), 'html.parser')
    for tag in body.select('script, style, template, nav, button, select, textarea, [hidden], '
                           '[aria-hidden=true], annotation, svg title, svg desc'):
        tag.decompose()
    text = body.get_text(' ', strip=True)
    cjk = re.compile(r'[\u3400-\u9fff\u3040-\u30ff\uac00-\ud7af]')
    characters = len(cjk.findall(text))
    words = len(re.findall(r'[^\W_]+', cjk.sub(' ', text)))
    count = characters + words
    minutes = max(1, int(characters / 250 + words / 150 + 0.5))
    if chinese:
        return f'本文约{count}字，讲解约{minutes}分钟'
    return f'About {count} words · {minutes} min talk'


def navigation(items, language, article):
    chinese = language.lower().startswith('zh')
    label = '目录' if chinese else 'Contents'
    progress = '阅读进度' if chinese else 'Reading progress'
    subheadings = '子目录：' if chinese else 'Subheadings: '
    roots, stack = [], []
    for item in items:
        level = item.get('level', 2)
        node = {'item': item, 'children': []}
        while stack and stack[-1]['item'].get('level', 2) >= level:
            stack.pop()
        (stack[-1]['children'] if stack else roots).append(node)
        stack.append(node)

    branch_count = 0

    def render(nodes, list_id=''):
        nonlocal branch_count
        rows = []
        for node in nodes:
            item, children = node['item'], node['children']
            link = (f'<a data-reader-link href="#{escape(item["anchor"], quote=True)}">'
                    f'{escape(item["title"])}</a>')
            if not children:
                rows.append(f'<li>{link}</li>')
                continue
            branch_count += 1
            branch_id = f'lm-reader-branch-{branch_count}'
            button = (f'<button type="button" hidden data-reader-disclosure aria-expanded="true" '
                      f'aria-controls="{branch_id}" aria-label="{escape(subheadings + item["title"], quote=True)}">'
                      '</button>')
            rows.append(f'<li data-reader-branch>{link}{button}{render(children, branch_id)}</li>')
        attribute = f' id="{list_id}"' if list_id else ''
        return f'<ol{attribute}>' + ''.join(rows) + '</ol>'
    return (
        f'<aside id="lm-reader"><p id="lm-reader-estimate">{reading_estimate(article, chinese)}</p>'
        f'<details id="lm-reader-menu" open><summary>{label}</summary>'
        f'<nav aria-label="{label}">{render(roots)}</nav></details>'
        f'<progress id="lm-reader-progress" max="100" value="0" aria-label="{progress}"></progress></aside>'
    )


READER_CSS = """
#lm-reader{position:sticky;top:0;z-index:10000;background:#fafbf9;color:#263d47;
font:14px/1.6 system-ui,sans-serif;border-bottom:1px solid #dce3e5;padding:10px 22px;box-sizing:border-box}
#lm-reader *{box-sizing:border-box}
#lm-reader details{margin:0;padding:0;border:0;background:transparent;border-radius:0}
#lm-reader summary{cursor:pointer;font:600 14px/1.6 system-ui,sans-serif;color:#263d47;display:list-item}
#lm-reader-estimate{margin:0 0 8px;font:13px/1.6 system-ui,sans-serif;color:#435761}
#lm-reader nav{display:block;margin:12px 0 0;padding:0;max-height:55vh;overflow:auto}
#lm-reader ol{list-style:none;margin:0;padding:0}
#lm-reader li{margin:0;padding:0}
#lm-reader li>ol{margin-left:8px;padding-left:8px;border-left:1px solid #dce3e5}
#lm-reader nav>ol>li>a{font-weight:600}
#lm-reader[data-reader-interactive] li[data-reader-branch]{display:grid;grid-template-columns:minmax(0,1fr) 26px}
#lm-reader li[data-reader-branch]>ol{grid-column:1/-1}
#lm-reader [hidden]{display:none!important}
#lm-reader button[data-reader-disclosure]{display:grid;place-items:center;align-self:start;justify-self:center;
width:24px;height:30px;margin:4px 0 0;padding:0;border:0;border-radius:4px;cursor:pointer;
background:transparent;color:#435761}
#lm-reader button[data-reader-disclosure]:hover{background:#e6efec}
#lm-reader button[data-reader-disclosure]::before{content:"";width:6px;height:6px;
border:solid currentColor;border-width:0 1.5px 1.5px 0;transform:rotate(-45deg)}
#lm-reader button[data-reader-disclosure][aria-expanded="true"]::before{transform:rotate(45deg)}
#lm-reader a{display:block;padding:8px 10px;margin:0;border:0;border-radius:6px;
font:14px/1.6 system-ui,sans-serif;text-decoration:none;color:#435761;background:transparent}
#lm-reader a[aria-current="location"]{background:#e6efec;color:#174b40;font-weight:650}
#lm-reader a:focus-visible,#lm-reader summary:focus-visible,#lm-reader button:focus-visible{
outline:2px solid #276d5a;outline-offset:2px}
#lm-reader-progress{display:block;width:100%;height:3px;margin:7px 0 0;accent-color:#276d5a;border:0}
main>section[data-section-key]{scroll-margin-top:86px}
@media(min-width:1180px){#lm-reader{position:fixed;inset:0 auto 0 0;width:230px;padding:24px 16px;
border-bottom:0;border-right:1px solid #dce3e5;overflow:auto}
#lm-reader nav{max-height:none}
body>main{margin-left:max(250px,calc((100vw - 68rem + 230px)/2));margin-right:20px;max-width:68rem}
#lm-reader-progress{position:sticky;bottom:0}main>section[data-section-key]{scroll-margin-top:24px}}
@media screen and (min-width:1180px){
html[data-lazymind-topic-explainer] body:has(> #lm-reader) {
  width: auto; max-width: none; margin-inline: 0; padding-inline: 0; }
}
@media print{#lm-reader{display:none}body>main{margin:0;max-width:none}}
""".strip()

READER_JS = """
(()=>{
const root=document.getElementById('lm-reader');if(!root)return;
const menu=document.getElementById('lm-reader-menu');
const links=[...root.querySelectorAll('[data-reader-link]')];
function targetOf(a){let id=a.hash.slice(1);try{id=decodeURIComponent(id);}catch{}
 return document.getElementById(id);}
const chapters=links.map(targetOf);
const progress=document.getElementById('lm-reader-progress');
const wide=window.matchMedia('(min-width:1180px)');
const branches=root.querySelectorAll('button[data-reader-disclosure]');
if(branches.length)root.setAttribute('data-reader-interactive','');
branches.forEach(button=>{
 button.hidden=false;
 button.addEventListener('click',()=>{
  const list=button.nextElementSibling;
  list.hidden=!list.hidden;
  button.setAttribute('aria-expanded',String(!list.hidden));
 });
});
let navigated=null,navigatedAt=0;
root.addEventListener('click',event=>{
 const a=event.target.closest('a[data-reader-link]');if(!a)return;
 event.preventDefault();const target=targetOf(a);if(!target)return;
 for(let ancestor=target.parentElement;ancestor;ancestor=ancestor.parentElement){
  if(ancestor.tagName==='DETAILS')ancestor.open=true;
 }
 if(!wide.matches)menu.open=false;
 target.scrollIntoView({block:'start',behavior:'instant'});
 navigated=target;navigatedAt=document.scrollingElement.scrollTop;
 target.setAttribute('tabindex','-1');target.focus({preventScroll:true});update();
});
function update(){
 const edge=wide.matches?32:root.getBoundingClientRect().height+24;let index=0;
 chapters.forEach((node,i)=>{
  if(!node)return;
  if(node.getClientRects&&!node.getClientRects().length)return;
  const margin=parseFloat(getComputedStyle(node).scrollMarginTop)||0;
  if(node.getBoundingClientRect().top<=Math.max(edge,margin)+1)index=i;
 });
 if(navigated&&Math.abs(document.scrollingElement.scrollTop-navigatedAt)<1){
  index=chapters.indexOf(navigated);
 }else navigated=null;
 links.forEach((a,i)=>{if(i===index)a.setAttribute('aria-current','location');else a.removeAttribute('aria-current');});
 const el=document.scrollingElement,max=el.scrollHeight-el.clientHeight;
 progress.value=max>0?Math.min(100,Math.max(0,el.scrollTop/max*100)):100;
}
let pending=false;
window.addEventListener('scroll',()=>{
 if(!pending){pending=true;requestAnimationFrame(()=>{pending=false;update();});}
},{passive:true});
window.addEventListener('resize',update);window.addEventListener('load',update);update();
})();
""".strip()
