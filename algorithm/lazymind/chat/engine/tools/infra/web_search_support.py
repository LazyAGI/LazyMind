from __future__ import annotations

import copy
import ipaddress
import os
import socket
from typing import Any, Dict, List
from urllib.parse import urljoin, urlparse

import requests
from bs4 import BeautifulSoup

from lazymind.chat.engine.tools._utils import absolute_url
from lazymind.config import config as _cfg

_MAX_FETCH_BYTES = 1024 * 1024
_MAX_REDIRECTS = 5
_MAX_PAGE_LINKS = 50
_ALLOWED_URL_SCHEMES = {'http', 'https'}
_TEXT_CONTENT_TYPES = {
    'application/atom+xml',
    'application/json',
    'application/rss+xml',
    'application/xml',
}


def coerce_web_int(value: Any, default: int) -> int:
    if value is None or value == '':
        return default
    try:
        return int(value)
    except (TypeError, ValueError):
        return default


def is_public_ip_address(value: str) -> bool:
    try:
        return ipaddress.ip_address(value).is_global
    except ValueError:
        return False


def resolve_public_host(hostname: str) -> None:
    try:
        addrinfos = socket.getaddrinfo(hostname, None, type=socket.SOCK_STREAM)
    except socket.gaierror as exc:
        raise ValueError(f'could not resolve url host: {hostname}') from exc

    resolved_ips = {item[4][0] for item in addrinfos}
    if not resolved_ips:
        raise ValueError(f'could not resolve url host: {hostname}')

    blocked_ips = [ip for ip in resolved_ips if not is_public_ip_address(ip)]
    if blocked_ips:
        raise ValueError('url host resolves to a non-public address')


def validate_public_http_url(url: str) -> str:
    parsed = urlparse(url)
    if parsed.scheme not in _ALLOWED_URL_SCHEMES:
        raise ValueError('url scheme must be http or https')
    if not parsed.hostname:
        raise ValueError('url host is required')
    if parsed.username or parsed.password:
        raise ValueError('url credentials are not allowed')

    hostname = parsed.hostname.rstrip('.')
    if not hostname:
        raise ValueError('url host is required')
    resolve_public_host(hostname)
    return url


def read_limited_response(response: requests.Response, max_bytes: int = _MAX_FETCH_BYTES) -> None:
    chunks: List[bytes] = []
    total = 0
    truncated = False
    for chunk in response.iter_content(chunk_size=16384):
        if not chunk:
            continue
        remaining = max_bytes - total
        if remaining <= 0:
            truncated = True
            break
        chunks.append(chunk[:remaining])
        total += len(chunk[:remaining])
        if len(chunk) > remaining:
            truncated = True
            break
    response._content = b''.join(chunks)
    response._lazymind_response_truncated = truncated


def decode_response_text(response: requests.Response) -> str:
    encoding = str(response.encoding or '').lower()
    if not encoding or encoding in {'iso-8859-1', 'latin-1', 'latin1'}:
        encoding = str(response.apparent_encoding or 'utf-8')
    try:
        return response.content.decode(encoding, errors='replace')
    except LookupError:
        return response.content.decode('utf-8', errors='replace')


def _response_media_type(response: requests.Response) -> str:
    content_type = str(response.headers.get('Content-Type') or '').lower()
    return content_type.split(';', 1)[0].strip()


def _looks_like_pdf(response: requests.Response, url: str) -> bool:
    media_type = _response_media_type(response)
    if media_type == 'application/pdf':
        return True
    path = urlparse(url).path.lower()
    return path.endswith('.pdf') and media_type in {'', 'application/octet-stream', 'binary/octet-stream'}


def fetch_public_url(
    session: requests.Session,
    url: str,
    *,
    timeout: int,
    headers: Dict[str, str],
) -> requests.Response:
    current_url = validate_public_http_url(url)
    pdf_max = coerce_web_int(_cfg['url_fetch_pdf_max_bytes'], 100 * 1024 * 1024)
    for _ in range(_MAX_REDIRECTS + 1):
        response = session.get(
            current_url,
            timeout=timeout,
            headers=headers,
            allow_redirects=False,
            stream=True,
        )

        if not response.is_redirect:
            limit = pdf_max if _looks_like_pdf(response, current_url) else _MAX_FETCH_BYTES
            read_limited_response(response, max_bytes=limit)
            return response

        location = response.headers.get('Location')
        response.close()
        if not location:
            raise ValueError('redirect response is missing Location header')
        current_url = validate_public_http_url(urljoin(current_url, location))

    raise ValueError('too many redirects while fetching url')


def _preserve_math_sources(root) -> None:
    """Read one coherent TeX representation, leaving fallback text when none exists."""
    for formula in root.find_all('math'):
        annotation = formula.find('annotation', attrs={'encoding': 'application/x-tex'})
        tex = (annotation.get_text().strip() if annotation else '') or (formula.get('alttext') or '').strip()
        if not tex:
            continue
        display = formula.get('display') == 'block'
        target = formula
        katex = formula.find_parent(class_='katex')
        if katex is not None:
            # KaTeX has both accessible MathML and a rendered HTML copy.
            target = katex
            display = display or katex.find_parent(class_='katex-display') is not None
        target.replace_with(('\\[' + tex + '\\]') if display else ('\\(' + tex + '\\)'))
    # MathJax source scripts hold formulas, not executable page code.
    for formula in root.find_all('script', type=lambda value: value and value.startswith('math/tex')):
        tex = formula.get_text().strip()
        display = 'mode=display' in formula.get('type', '').replace(' ', '')
        formula.replace_with(('\\[' + tex + '\\]') if display else ('\\(' + tex + '\\)'))


def _extract_readable_text(soup: BeautifulSoup) -> str:
    content_root = soup.body or soup
    for tag in content_root.find_all(['script', 'style', 'noscript']):
        tag.decompose()
    text = content_root.get_text('\n', strip=True)
    return '\n'.join(line.strip() for line in text.splitlines() if line.strip())


def extract_web_page_title(soup: BeautifulSoup) -> str:
    if soup.title and soup.title.string:
        return soup.title.string.strip()
    heading = soup.find('h1')
    if heading:
        return heading.get_text(' ', strip=True)
    return ''


def _extract_page_links(soup: BeautifulSoup, base_url: str) -> List[Dict[str, Any]]:
    links: List[Dict[str, Any]] = []
    seen: set[str] = set()
    for tag in soup.find_all(['a', 'area'], href=True):
        href = str(tag.get('href') or '').strip()
        if not href or href.startswith('#'):
            continue
        target = urljoin(base_url, href)
        parsed = urlparse(target)
        if (parsed.scheme not in _ALLOWED_URL_SCHEMES or not parsed.hostname
                or parsed.username or parsed.password):
            continue
        normalized = parsed._replace(fragment='').geturl()
        if normalized in seen:
            continue
        seen.add(normalized)
        links.append({
            'text': tag.get_text(' ', strip=True)[:200],
            'target_url': normalized,
        })
        if len(links) >= _MAX_PAGE_LINKS:
            break
    return links


def _paper_figure_links(root, page_url, base_href):
    page = urlparse(page_url)
    base = urljoin(page_url, base_href or '')
    links, seen = [], set()
    for figure in root.find_all('figure'):
        caption = figure.find('figcaption')
        for image in figure.select('img[src]'):
            target = urlparse(urljoin(base, image['src']))
            if (target.scheme != page.scheme or target.netloc != page.netloc
                    or target.username or target.password or target.fragment):
                continue
            url = target.geturl()
            if url == page_url or url in seen or len(url) > 2048:
                continue
            seen.add(url)
            links.append({'kind': 'figure', 'target_url': url,
                          'text': (caption.get_text(' ', strip=True) if caption else image.get('alt', ''))[:200]})
            if len(links) >= _MAX_PAGE_LINKS:
                return links
    return links


def fetch_paper_figure(url):
    """Fetch a discovered figure without redirects, credentials, or unbounded responses."""
    url = validate_public_http_url(url)
    with requests.Session() as session:
        session.trust_env = False
        with session.get(url, allow_redirects=False, timeout=coerce_web_int(_cfg['web_search_timeout'], 10),
                         stream=True) as response:
            if response.status_code != 200 or _response_media_type(response) not in {
                    'image/jpeg', 'image/png', 'image/webp', 'image/gif'}:
                raise ValueError('The figure has no supported raster image. Use the corresponding PDF.')
            read_limited_response(response, 8 * 1024**2)
            if response._lazymind_response_truncated:
                raise ValueError('The figure exceeds 8 MiB. Use the corresponding PDF.')
            return response.content


def _page_content(content: str, max_chars: int, offset: int, response_truncated: bool) -> Dict[str, Any]:
    page = content[offset:offset + max_chars]
    next_offset = offset + len(page)
    more = next_offset < len(content)
    read = {'offset': offset, 'limit': max_chars, 'response_truncated': response_truncated}
    if more or not response_truncated:
        read.update(more=more, next_offset=next_offset)
    return {'content': page, 'content_truncated': more or response_truncated, 'content_read': read}


def _ingest_fetched_pdf(
    response: requests.Response,
    *,
    normalized_url: str,
    final_url: str,
    content_type: str,
    truncated: bool,
    native_pdf: bool = False,
) -> Dict[str, Any]:
    if truncated:
        raise ValueError('pdf exceeds the url_fetch download size limit')
    from pathlib import Path
    from urllib.parse import unquote

    from lazymind.chat.engine.tools.file_resources.ingest import ingest_pdf_file

    name = Path(unquote(urlparse(final_url).path)).name or 'download.pdf'
    if not name.lower().endswith('.pdf'):
        name = f'{name}.pdf'
    import tempfile
    with tempfile.NamedTemporaryFile(suffix='.pdf', delete=False) as tmp:
        tmp.write(response.content or b'')
        tmp_path = tmp.name
    try:
        manifest = ingest_pdf_file(
            tmp_path,
            source='web',
            source_url=normalized_url,
            display_name=name,
            native_pdf=native_pdf,
        )
    finally:
        try:
            os.unlink(tmp_path)
        except OSError:
            pass
    return {
        'status': 'ok',
        'source_status': 'pdf_ingested',
        'url': normalized_url,
        'final_url': final_url,
        'status_code': response.status_code,
        'content_type': content_type,
        'title': name,
        'content': '',
        'content_truncated': False,
        'links': [],
        'file_id': manifest.get('file_id'),
        'display_name': manifest.get('display_name'),
        'pages': manifest.get('pages'),
        'parse_status': manifest.get('parse_status'),
        'parse_error': manifest.get('parse_error'),
    }


def fetch_url_content(url: str, offset: int = 0, limit: int | None = None, *,
                      content_cache: dict | None = None, max_text_length: int | None = None,
                      prefer_main_content: bool = False, native_pdf: bool = False) -> Dict[str, Any]:
    """Fetch a page; optional caller-owned cache preserves one request's extracted text snapshot.

    PDFs deliberately bypass this cache to retain ingestion and workspace authorization.
    Public tools retain their configured page cap unless a caller supplies an override.
    """
    if type(offset) is not int or offset < 0:
        raise ValueError('offset must be a non-negative integer')
    if limit is not None and (type(limit) is not int or limit <= 0):
        raise ValueError('limit must be a positive integer')
    if max_text_length is not None and (type(max_text_length) is not int or max_text_length <= 0):
        raise ValueError('max_text_length must be a positive integer')
    text_limit = (max_text_length if max_text_length is not None
                  else max(200, coerce_web_int(_cfg['url_fetch_max_length'], 4000)))
    if limit is not None:
        text_limit = min(limit, text_limit)
    normalized_url = absolute_url(url)
    if not normalized_url:
        raise ValueError('url is required')
    normalized_url = validate_public_http_url(normalized_url)
    cache_key = (normalized_url, prefer_main_content)
    if content_cache is not None and cache_key in content_cache:
        metadata, text, truncated = content_cache[cache_key]
        return {**copy.deepcopy(metadata), **_page_content(text, text_limit, offset, truncated)}

    timeout = coerce_web_int(_cfg['web_search_timeout'], 10)
    headers = {
        'User-Agent': (
            'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 '
            '(KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36'
        )
    }

    with requests.sessions.Session() as session:
        response = fetch_public_url(
            session,
            normalized_url,
            timeout=timeout,
            headers=headers,
        )
        response.raise_for_status()

    content_type = str(response.headers.get('Content-Type') or '').lower()
    response_truncated = bool(getattr(response, '_lazymind_response_truncated', False))
    final_url = response.url or normalized_url
    media_type = content_type.split(';', 1)[0].strip()
    is_html = media_type in {'text/html', 'application/xhtml+xml'}
    is_text = media_type.startswith('text/') or media_type in _TEXT_CONTENT_TYPES
    if _looks_like_pdf(response, final_url):
        return _ingest_fetched_pdf(
            response,
            normalized_url=normalized_url,
            final_url=final_url,
            content_type=content_type,
            truncated=response_truncated,
            native_pdf=native_pdf,
        )
    if not is_html and not is_text:
        display_content_type = media_type or 'unknown'
        raise ValueError(f'unsupported url content type: {display_content_type}')

    response_text = decode_response_text(response)
    if is_html:
        soup = BeautifulSoup(response_text, 'html.parser')
        title = (extract_web_page_title(soup) or (urlparse(final_url).hostname or ''))[:300]
        root = soup
        extraction = 'Full page body; no single semantic article or main region was available.'
        if prefer_main_content:
            main = soup.find('main')
            if main is None:
                main = soup.find(attrs={'role': 'main'})
            articles = (main or soup).find_all('article')
            if len(articles) == 1:
                root = articles[0]
                extraction = 'Complete article region; site navigation outside the article is omitted.'
            elif main is not None:
                root = main
                extraction = 'Complete main region; site navigation outside main is omitted.'
            if root is not soup:
                for navigation in root.find_all(['nav']):
                    navigation.decompose()
            _preserve_math_sources(root)
        links = _extract_page_links(root, final_url)
        if prefer_main_content:
            base = soup.find('base', href=True)
            links += _paper_figure_links(root, final_url, base.get('href') if base else None)
        text = _extract_readable_text(root)
    else:
        title, links, text = '', [], response_text.strip()
    metadata = {
        'status': 'ok',
        'source_status': 'ok' if is_html else 'non_html',
        'url': normalized_url,
        'final_url': final_url,
        'status_code': response.status_code,
        'content_type': content_type,
        'title': title,
        'links': links,
    }
    if is_html and prefer_main_content:
        metadata['source_extraction'] = (
            extraction + ' Follow content_read for remaining text; links are from this region.'
        )
    if content_cache is not None:
        snapshot = (copy.deepcopy(metadata), text, response_truncated)
        content_cache[cache_key] = snapshot
        # Alias only the observed redirect destination, never guessed slash/canonical variants.
        content_cache[(final_url, prefer_main_content)] = snapshot
    return {**metadata, **_page_content(text, text_limit, offset, response_truncated)}
