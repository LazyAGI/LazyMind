"""Publish an ordinary workspace HTML file; authoring has no chapter schema."""
import base64
from pathlib import PurePosixPath
import posixpath

from bs4 import BeautifulSoup, Doctype
from lazyllm.tools.agent import ToolExecutionError

from .architecture import compile_figures
from .document import _BASE_STYLES, _CSP
from .math_rendering import render_math
from .reading import navigation, READER_CSS, READER_JS


def section_headings(root):
    headings = [tag for tag in root.find_all(['h1', 'h2', 'h3', 'h4', 'h5'])
                if not any(parent.name in ('figure', 'figcaption') or parent.get('role') == 'figure'
                           for parent in tag.parents)]
    return [tag for tag in headings if tag.name != 'h1'] or headings


def _embed_source_images(soup, source_image):
    total = 0
    for image in soup.select('img[data-source-path]'):
        path = image['data-source-path']
        if source_image is None:
            raise ToolExecutionError('Source images require a conversation workspace.')
        try:
            page = int(image.get('data-page', 0))
            region = ([float(point) for point in image['data-pdf-region'].split(',')]
                      if image.has_attr('data-pdf-region') else None)
        except ValueError as exc:
            raise ToolExecutionError('Use an integer data-page and four comma-separated PDF points.') from exc
        pixels = source_image(path, page=page, pdf_region=region)
        total += len(pixels)
        if total > 12 * 1024**2:
            raise ToolExecutionError('Original figures exceed 12 MiB. Crop to the relevant regions.')
        image['src'] = 'data:image/png;base64,' + base64.b64encode(pixels).decode('ascii')
        image.attrs.pop('srcset', None)
        for attr in ('data-source-path', 'data-page', 'data-pdf-region'):
            image.attrs.pop(attr, None)


def prepare_html(content, path, read_file, title='', language='zh-CN', *, source_image=None):
    soup = BeautifulSoup(content, 'html.parser')
    if not soup.get_text(strip=True):
        raise ToolExecutionError('The HTML file has no readable content.')
    # Preserve authored structure and head resources, but normalize document framing.
    if soup.html is None:
        wrapper = BeautifulSoup('<html><head></head><body></body></html>', 'html.parser')
        for child in list(soup.contents):
            if not isinstance(child, Doctype):
                wrapper.body.append(child.extract())
        soup = wrapper
    if soup.head is None:
        soup.html.insert(0, soup.new_tag('head'))
    if soup.body is None:
        body = soup.new_tag('body')
        for child in list(soup.html.contents):
            if child is not soup.head:
                body.append(child.extract())
        soup.html.append(body)
    for old in soup.select('#lm-reader, [data-lm-runtime]'):
        old.decompose()
    for meta in soup.select('meta[http-equiv]'):
        if str(meta.get('http-equiv', '')).lower() == 'content-security-policy':
            meta.decompose()
    if soup.body.find('main') is None:
        main = soup.new_tag('main')
        for child in list(soup.body.contents):
            main.append(child.extract())
        soup.body.append(main)
    main = soup.body.find('main')
    heading = main.find(['h1', 'h2'])
    title = title.strip() or (soup.title.get_text(strip=True) if soup.title else '') or (
        heading.get_text(strip=True) if heading else PurePosixPath(path).stem)
    if soup.title:
        soup.title.string = title
    else:
        tag = soup.new_tag('title')
        tag.string = title
        soup.head.append(tag)
    soup.html['lang'] = language
    soup.html.attrs.pop('data-lazymind-technical-explainer', None)
    soup.html['data-lazymind-topic-explainer'] = ''
    for attrs in ({'charset': 'utf-8'}, {'name': 'viewport', 'content': 'width=device-width,initial-scale=1'},
                  {'http-equiv': 'Content-Security-Policy', 'content': _CSP}):
        tag = soup.new_tag('meta', attrs=attrs)
        soup.head.insert(0, tag)
    # Inline local authored CSS/JS so downloaded publications work offline.
    for tag, attribute in [(t, 'href') for t in soup.select('link[rel~=stylesheet][href]')] + [
            (t, 'src') for t in soup.select('script[src]')]:
        if tag.name == 'script' and tag.has_attr('async'):
            raise ToolExecutionError('Use defer or an ordinary local script; async loading is not supported offline.')
        ref = tag.get(attribute, '')
        if ':' in ref or ref.startswith('//'):
            raise ToolExecutionError('Use workspace-local CSS/JavaScript or inline code; remote resources are disabled.')
        local = posixpath.normpath(posixpath.join(posixpath.dirname(path), ref))
        value = read_file(local)
        inline = soup.new_tag('style' if tag.name == 'link' else 'script')
        if tag.name == 'script' and tag.get('type'):
            inline['type'] = tag['type']
        inline.string = value
        if tag.name == 'link' and tag.get('media'):
            inline['media'] = tag['media']
        if tag.name == 'script' and tag.has_attr('defer'):
            tag.decompose()
            soup.body.append(inline)
        else:
            tag.replace_with(inline)
    _embed_source_images(soup, source_image)
    compile_figures(soup, path, read_file)
    items = []
    headings = section_headings(main)
    used = {tag.get('id') for tag in soup.find_all(id=True)}
    for i, tag in enumerate(headings, 1):
        anchor = tag.get('id')
        if not anchor or len(soup.find_all(id=anchor)) > 1:
            anchor = f'lm-heading-{i}'
            while anchor in used:
                anchor += '-x'
            tag['id'] = anchor
            used.add(anchor)
        items.append({'key': anchor, 'title': tag.get_text(' ', strip=True), 'anchor': anchor,
                      'level': int(tag.name[1])})
    nav = BeautifulSoup(navigation(items, language, main), 'html.parser')
    soup.body.insert(0, nav)
    heading_selector = ','.join(f'main h{level}[id]' for level in range(1, 6))
    for css in (_BASE_STYLES, READER_CSS + f'\n{heading_selector}' + '{scroll-margin-top:86px}'
                '\n@media(min-width:1180px){' + heading_selector + '{scroll-margin-top:24px}}'):
        style = soup.new_tag('style', attrs={'data-lm-runtime': ''})
        style.string = css
        soup.head.append(style)
    script = soup.new_tag('script', attrs={'data-lm-runtime': ''})
    script.string = READER_JS
    soup.body.append(script)
    return title, '<!doctype html>\n' + render_math(str(soup.html), path)
