"""Resolve a page's explicit table citations against the deck's extracted sources."""
from __future__ import annotations

import json
import re
from pathlib import Path

_REFERENCE = re.compile(r'(?:\bTable\s+|表\s*)(\d+)(?!\d|\.\d)', re.I)
_CAPTION = re.compile(r'^\s*(?:Table\s+|表\s*)(\d+)\s*[:：.．]\s*\S', re.I)
_NEXT_CAPTION = re.compile(r'^\s*(?:Table|Figure|Fig\.|图|表)\s*\d+\s*[:：.．]', re.I)

_SECTION = re.compile(r'^\s*\d+(?:\.\d+)*\s+[A-Z][A-Z .-]{3,}\s*$')
_NUMBER = re.compile(r'(?<!\w)[−+-]?\d+(?:[.,]\d+)*(?:%|‰)?(?!\w)')
_TABLE_NOTE = re.compile(r'^\s*(?:notes?\b|source\s*:|[注＊*†‡])', re.I)


def extracted_documents(info_pack: dict, cited_by: str) -> list[dict]:
    if not _REFERENCE.search(cited_by):
        return []
    source = info_pack.get('raw_document_excerpts') or {}
    if not source.get('enabled') or not source.get('path'):
        return []
    path = Path(source['path'])
    if not path.is_file():
        return []
    return json.loads(path.read_text(encoding='utf-8')).get('documents') or []


def cited_table_excerpts(page_text: str, documents: list[dict], *, budget: int = 5000) -> list[dict]:
    """Return bounded verbatim evidence only when a numbered caption is unambiguous."""
    numbers = list(dict.fromkeys(_REFERENCE.findall(page_text)))
    if not numbers:
        return []
    matches = {number: [] for number in numbers}
    for document in documents:
        lines = (document.get('text') or '').splitlines()
        for index, line in enumerate(lines):
            caption = _CAPTION.match(line)
            if caption and caption[1] in matches:
                matches[caption[1]].append((Path(document.get('path') or '').name, lines, index))
    evidence = []
    for number in numbers:
        if len(matches[number]) != 1 or budget <= 0:
            continue
        source, lines, index = matches[number][0]
        section = [lines[index]]
        length = len(section[0])
        numeric_rows = []
        for next_index in range(index + 1, len(lines)):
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
        if text:
            evidence.append({'source': source, 'table': number, 'excerpt': text})
            budget -= len(text)
    return evidence
