"""Resolve a page's explicit table citations against the deck's extracted sources."""
from __future__ import annotations

import json
import re
from pathlib import Path

_TABLE_ID = r'\d+(?:[.．]\d+)*(?![\dA-Za-z_]|[.．]\d)'
_REFERENCE = re.compile(rf'(?:\bTable\s+|表\s*)({_TABLE_ID})', re.I)
_CAPTION = re.compile(rf'^\s*(?:Table\s+|表\s*)({_TABLE_ID})\s*[:：.．]\s*\S', re.I)
_NEXT_CAPTION = re.compile(rf'^\s*(?:Table|Figure|Fig\.|图|表)\s*{_TABLE_ID}\s*[:：.．]', re.I)

_SECTION = re.compile(r'^\s*\d+(?:\.\d+)*\s+[A-Z][A-Z .-]{3,}\s*$')
_NUMBER = re.compile(r'(?<!\w)[−+-]?\d+(?:[.,]\d+)*(?:%|‰)?(?!\w)')
_TABLE_NOTE = re.compile(r'^\s*(?:notes?\b|source\s*:|[注＊*†‡])', re.I)


def extracted_documents(info_pack: dict, cited_by: str) -> list[dict]:
    return read_extracted_documents(info_pack) if _REFERENCE.search(cited_by) else []


def read_extracted_documents(info_pack: dict) -> list[dict]:
    source = info_pack.get('raw_document_excerpts') or {}
    if not source.get('enabled') or not source.get('path'):
        return []
    try:
        raw = json.loads(Path(source['path']).read_text(encoding='utf-8'))
    except (OSError, ValueError):
        return []
    documents = raw.get('documents') if isinstance(raw, dict) else None
    return [doc for doc in documents if isinstance(doc, dict)] if isinstance(documents, list) else []


def cited_table_excerpts(page_text: str, documents: list[dict], *, budget: int = 5000) -> list[dict]:
    """Return bounded verbatim evidence only when a numbered caption is unambiguous."""
    numbers = list(dict.fromkeys(number.replace('．', '.') for number in _REFERENCE.findall(page_text)))
    if not numbers:
        return []
    matches = {number: [] for number in numbers}
    for document in documents:
        text = document.get('text')
        if not isinstance(text, str):
            continue
        lines = text.splitlines()
        for index, line in enumerate(lines):
            caption = _CAPTION.match(line)
            if caption:
                number = caption[1].replace('．', '.')
                if number in matches:
                    matches[number].append((Path(document.get('path') or '').name, lines, index))
    evidence = []
    for number in numbers:
        if len(matches[number]) != 1 or budget <= 0:
            continue
        source, lines, index = matches[number][0]
        first_row = index + 1
        # PDF extractors may put a blank line between the caption and header.
        while first_row < len(lines) and not lines[first_row].strip():
            first_row += 1
        section = lines[index:first_row]
        length = sum(len(line) + 1 for line in section) - 1
        numeric_rows = []
        for next_index in range(first_row, len(lines)):
            line = lines[next_index]
            if not line.strip() or _NEXT_CAPTION.match(line) or _SECTION.match(line) or length >= budget:
                break
            section.append(line)
            length += len(line) + 1
            if len(_NUMBER.findall(line)) >= 2:
                numeric_rows.append(len(section))
        # Text extractors sometimes join the following paragraph directly to a
        # numeric table. Preserve labeled notes and stop after the final data row.
        if len(numeric_rows) >= 2:
            end = numeric_rows[-1]
            if end < len(section) and not _TABLE_NOTE.match(section[end]):
                section = section[:end]
        text = '\n'.join(section)
        if len(text) > budget:
            text = text[:budget].rpartition('\n')[0]
        rows = text.partition('\n')[2].strip()
        if not rows:
            continue
        # Across an empty line, require evidence of table cells before
        # treating the following block as part of the caption.
        if first_row > index + 1 and not any(
            len(_NUMBER.findall(line)) >= 2 or re.search(r'\S(?:\t+| {2,})\S', line)
            for line in rows.splitlines()
        ):
            continue
        evidence.append({'source': source, 'table': number, 'excerpt': text})
        budget -= len(text)
    return evidence
