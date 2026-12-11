"""Font resources shared by sparse HTML edits and native PPTX edits.

Resolve licensed font bytes before changing a document. HTML references shared
resources; editable PPTX embeds the same verified fonts during export.
"""
import hashlib
import io
import os
from pathlib import Path
import re
import shutil
import subprocess
import unicodedata

from fontTools.ttLib import TTFont

from .font_library import FontUnavailableError, ensure_font, font_library_root, local_fonts, register_font, font_face_css


def editable_embedding(fs_type):
    return not (fs_type & (2 | 512)) and (not (fs_type & 4) or bool(fs_type & 8))


def font_bytes(record):
    data = (font_library_root() / record['file']).read_bytes()
    if hashlib.sha256(data).hexdigest() != record['id']:
        raise ValueError('Font resource changed; import the font again')
    with TTFont(io.BytesIO(data)) as font:
        if not editable_embedding(int(getattr(font.get('OS/2'), 'fsType', 0))):
            raise ValueError(f'字体 {record["family"]!r} 不允许嵌入可编辑文档；请选择其他字体')
    return data


def _system_font_paths():
    fc_list = shutil.which('fc-list')
    if fc_list:
        try:
            result = subprocess.run([fc_list, '--format=%{file}\n'], capture_output=True,
                                    text=True, encoding='utf-8', errors='replace', check=True, timeout=15)
            yield from (Path(p) for p in sorted(set((result.stdout or '').splitlines()))
                        if p and '\ufffd' not in p)
        except (OSError, subprocess.SubprocessError, UnicodeError):
            pass
    roots = [Path('/System/Library/Fonts'), Path('/Library/Fonts'), Path.home() / 'Library/Fonts',
             Path('/usr/share/fonts'), Path('/usr/local/share/fonts'),
             Path(os.environ.get('WINDIR', 'C:/Windows')) / 'Fonts']
    if user_fonts := os.environ.get('LOCALAPPDATA'):
        roots.append(Path(user_fonts) / 'Microsoft/Windows/Fonts')
    for root in roots:
        if root.is_dir():
            yield from root.rglob('*')


def portable_font_faces(family, allow_download=False, *, allow_system_only=False):
    family = ensure_font(family, allow_download)
    records = [r for r in local_fonts() if family.casefold() in {a.casefold() for a in r['aliases']}]
    installed = False
    if not records:
        from .presentation_edit import office_yahei_font_paths
        office_fonts = office_yahei_font_paths()
        # Resolve by actual name-table entries, never by filename or a fallback.
        sources = dict.fromkeys(_system_font_paths(), True)
        for source in office_fonts:
            sources.setdefault(source, False)
        for source, is_system_font in sources.items():
            if source.suffix.lower() not in {'.ttf', '.otf', '.ttc'}:
                continue
            try:
                from fontTools.ttLib import TTCollection
                collection = TTCollection(source) if source.suffix.lower() == '.ttc' else None
                fonts = collection.fonts if collection else [TTFont(source)]
                try:
                    for font in fonts:
                        aliases = {n.toUnicode().casefold() for n in font['name'].names if n.nameID in {1, 16}}
                        if family.casefold() not in aliases:
                            continue
                        installed |= is_system_font
                        if not editable_embedding(int(getattr(font.get('OS/2'), 'fsType', 0))):
                            continue
                        if collection:
                            import tempfile
                            with tempfile.TemporaryDirectory(prefix='font-import-') as folder:
                                extracted = Path(folder) / 'face.ttf'
                                font.save(extracted)
                                records.append(register_font(extracted))
                        else:
                            records.append(register_font(source))
                finally:
                    for font in fonts:
                        font.close()
            except (OSError, ValueError, KeyError):
                continue
    if not records:
        if allow_system_only and installed and os.environ.get('LAZYMIND_RUNTIME_MODE', '').lower() == 'local':
            return family, []
        raise FontUnavailableError(f'字体 {family!r} 没有可嵌入的字体文件；请导入允许嵌入的 TTF/OTF，或下载支持的开源字体')
    usable = [record for record in records if editable_embedding(record['fs_type'])]
    if not usable:
        if allow_system_only and os.environ.get('LAZYMIND_RUNTIME_MODE', '').lower() == 'local':
            # An imported face alone doesn't prove it is installed in the browser.
            from .presentation_edit import available_font_families
            if family.casefold() in {name.casefold() for name in available_font_families(include_managed=False)}:
                return family, []
        raise FontUnavailableError(f'字体 {family!r} 不允许嵌入可编辑文档；请选择其他字体')
    for record in usable:
        font_bytes(record)
    # PowerPoint has four face slots. Resolve intermediate weights consistently
    # before packaging so preview and export use the same bytes per slot.
    variants = {}
    for record in sorted(usable, key=lambda r: (abs(r['weight'] - (700 if r['weight'] >= 600 else 400)), r['id'])):
        variants.setdefault((record['style'], record['weight'] >= 600), record)
    return family, list(variants.values())


def check_glyphs(records, text):
    supported = None
    for record in records:
        with TTFont(io.BytesIO(font_bytes(record))) as font:
            glyphs = set((font.getBestCmap() or {}).keys())
            supported = glyphs if supported is None else supported & glyphs
    missing = sorted({c for c in text if not c.isspace() and not unicodedata.category(c).startswith('C')
                      and ord(c) not in (supported or set())})
    if missing:
        raise ValueError('目标字体缺少所选文字的字形：' + ''.join(missing[:24]) + '；未修改文档')


def package_html_fonts(html, family, records, text=''):
    """Reference reusable font resources; embed their verified bytes only in PPTX."""
    check_glyphs(records, text)
    # One package per family: repeated edits refresh references without duplicating
    # resources or dropping earlier edits to another scope/family.
    key = hashlib.sha256(family.casefold().encode()).hexdigest()[:24]
    pattern = rf'<style\b[^>]*\bid=["\']lazymind-portable-font-{key}["\'][^>]*>[\s\S]*?</style>'
    html = re.sub(pattern, '', html, flags=re.I)
    # Authored CSS may repeat the exact Host resource before we package it.
    # Keeping both makes file-origin renderers load the unmanaged relative URL
    # as well as the resolved managed face, causing document.fonts.load to fail.
    # Remove only identical basic faces; custom sources/ranges/descriptors stay.

    def deduplicate(match):
        def face(rule):
            declarations = {}
            for declaration in rule[1].split(';'):
                if not declaration.strip():
                    continue
                key, separator, value = declaration.partition(':')
                if not separator or key.strip().lower() in declarations:
                    return rule[0]
                declarations[key.strip().lower()] = value.strip()
            if set(declarations) != {'font-family', 'font-weight', 'font-style', 'src'}:
                return rule[0]
            if declarations['font-family'].strip('"\'').casefold() != family.casefold():
                return rule[0]
            source = re.fullmatch(
                r'url\(\s*(["\']?)(/static-files/presentation-fonts/[a-f0-9]{64}\.(?:ttf|otf))\1\s*\)',
                declarations['src'],
            )
            if source and any(source[2].endswith('/' + record['file'])
                              and declarations['font-weight'] == str(record['weight'])
                              and declarations['font-style'] == record['style'] for record in records):
                return ''
            return rule[0]
        return re.sub(r'@font-face\s*\{([^{}]*)\}', face, match[0], flags=re.I)
    html = re.sub(r'<style\b[^>]*>[\s\S]*?</style>', deduplicate, html, flags=re.I)
    blocks = [font_face_css(family, record) for record in records]
    block = (f'<style id="lazymind-portable-font-{key}" data-lazymind-font-required="true">'
             + ''.join(blocks) + '</style>')
    closing = re.search(r'</head\s*>', html, re.I)
    if closing:
        return html[:closing.start()] + block + html[closing.start():]
    opening = re.search(r'<html\b[^>]*>', html, re.I)
    if opening:
        return html[:opening.end()] + '<head>' + block + '</head>' + html[opening.end():]
    return block + html
