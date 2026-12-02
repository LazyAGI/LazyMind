"""Deterministic checks. The registered host sources are the authority for attribution."""
from __future__ import annotations

from collections import Counter
from decimal import Decimal
from hashlib import sha256
import math
import re

from lazymind.chat.service.technical_explainer import estimated_minutes

from .models import Brief, Deck, Evidence, Issue, Source

_VISUALS = {
    'point': 'items', 'comparison': 'columns', 'process': 'nodes',
    'case': 'items', 'code': 'lines', 'chart': 'items', 'summary': 'items',
}
_QUANTITY = re.compile(
    r'(?<![a-zA-Z0-9_.])([+-]?\d+(?:,\d{3})*(?:\.\d+)?)[ \t]*'
    r'(KiB|MiB|GiB|TiB|KB|MB|GB|TB|bytes?|ms|GHz|MHz|kHz|Hz|秒|分钟|小时|字节|毫秒|%|％)(?![a-zA-Z])',
    re.IGNORECASE,
)


def _quantities(text):
    return {(Decimal(number.replace(',', '')), unit.replace('％', '%'))
            for number, unit in _QUANTITY.findall(text)}


def _locate(source, locator):
    locator = locator.strip()
    if not locator:
        return None
    if locator in source.locators:
        passage = source.locators[locator]
        return passage if passage and passage in source.text else None
    match = re.fullmatch(r'L(\d+)(?:\s*[-–]\s*L?(\d+))?', locator, re.I)
    if match:
        # Comparing width first also avoids parsing unbounded decimal input as an int.
        lines = source.text.splitlines()
        first = match[1].lstrip('0') or '0'
        last = (match[2] or match[1]).lstrip('0') or '0'
        if max(len(first), len(last)) > len(str(len(lines))):
            return None
        start, end = int(first), int(last)
        return '\n'.join(lines[start - 1:end]) if 1 <= start <= end <= len(lines) else None
    lines = source.text.splitlines()
    for index, line in enumerate(lines):
        heading = re.fullmatch(r'(#{1,6})\s+(.+?)\s*', line)
        if heading and locator in (line.strip(), heading[2]):
            level = len(heading[1])
            end = next((i for i in range(index + 1, len(lines))
                        if re.match(r'^#{1,' + str(level) + r'}\s', lines[i])), len(lines))
            return '\n'.join(lines[index:end])
        if line.strip() == locator:
            return line
    return None


class _Problems:
    def __init__(self):
        self.items = []

    def add(
        self, category, target, observation, suggested_action, *,
        slide_id='', severity='error', evidence='', missing_link='',
    ):
        identity = '\x1f'.join((category, slide_id, target, observation, missing_link, evidence))
        self.items.append(Issue(
            issue_id='det-' + sha256(identity.encode()).hexdigest()[:16], slide_id=slide_id,
            severity=severity, category=category, target=target, observation=observation,
            missing_link=missing_link, evidence=evidence, suggested_action=suggested_action,
        ))

    def duplicates(self, items, category, target, slide_id=''):
        for key, count in Counter(items).items():
            if count > 1:
                self.add(category, target, f'Duplicate ID {key!r}.', 'Assign unique IDs.', slide_id=slide_id)


def validate_evidence(sources, evidence, *, claim_slides=None):
    """Audit claims against the supplied original sources before planning or while reviewing slides."""
    sources = [Source.model_validate(item) for item in sources]
    evidence = [Evidence.model_validate(item) for item in evidence]
    problems = _Problems()
    issue, duplicates = problems.add, problems.duplicates
    duplicates((s.source_id for s in sources), 'source', 'sources')
    duplicates((e.claim_id for e in evidence), 'evidence', 'claim_ids')
    by_source = {s.source_id: s for s in sources}
    by_claim = {e.claim_id: e for e in evidence}
    for fact in evidence:
        sid = (claim_slides or {}).get(fact.claim_id, '')
        position = {'slide_id': sid}
        src = by_source.get(fact.source_id)
        if fact.source_id and src is None:
            issue('evidence', fact.claim_id, 'Unregistered source ID.', 'Use the original supplied source.',
                  missing_link=fact.source_id, **position)
        elif fact.evidence_type == 'source_fact' and src is None:
            issue('evidence', fact.claim_id, 'A source fact has no source.', 'Cite an original source and locator.',
                  **position)
        elif src:
            passage = _locate(src, fact.locator)
            if not passage:
                issue('evidence', fact.claim_id, 'Source locator does not resolve.',
                      f'Source {src.source_id} has {len(src.text.splitlines())} line(s), '
                      'starting at L1. Use an existing line range or heading.',
                      missing_link=fact.locator or src.source_id, **position)
            elif fact.quote and fact.quote not in passage:
                issue('evidence', fact.claim_id, 'Quote does not occur in the located passage.',
                      'Use the exact quote or correct the locator.', evidence=fact.quote, **position)
            elif fact.evidence_type == 'source_fact':
                for number, unit in sorted(_quantities(fact.statement) - _quantities(passage)):
                    issue('quantity', fact.claim_id, f'{number} {unit} does not appear in the cited passage.',
                          'Correct the quantity, or identify the conversion or calculation as an inference.', **position)
        elif fact.quote or fact.locator:
            issue('evidence', fact.claim_id, 'A locator or quotation has no source.',
                  'Identify the supplied source or remove the unsupported attribution.', **position)
        for claim in fact.based_on:
            if claim not in by_claim or claim == fact.claim_id:
                issue('evidence', fact.claim_id, 'Unresolved supporting claim.',
                      'Reference a distinct, registered claim.', missing_link=claim, **position)

    return problems.items


def validate_deck(deck, *, brief, sources, evidence):
    """Validate a typed deck (or equivalent dicts) against its brief and original inputs."""
    deck = Deck.model_validate(deck)
    brief = Brief.model_validate(brief)
    evidence = [Evidence.model_validate(item) for item in evidence]
    by_claim = {item.claim_id: item for item in evidence}
    claim_slides = {}
    for slide in deck.slides:
        for claim_id in slide.claim_ids:
            claim_slides.setdefault(claim_id, slide.id)
    problems = _Problems()
    problems.items.extend(validate_evidence(sources, evidence, claim_slides=claim_slides))
    issues, issue, duplicates = problems.items, problems.add, problems.duplicates
    duplicates((s.id for s in deck.slides), 'structure', 'slides')

    introduced = set(brief.audience.known)
    unresolved = set()
    for slide in deck.slides:
        sid = slide.id
        for concept in slide.requires:
            if concept not in introduced and concept not in unresolved:
                unresolved.add(concept)
                issue('dependency', 'requires', f'Prerequisite {concept!r} has not been introduced.',
                      'Teach it on an earlier slide or align it with declared audience knowledge.',
                      slide_id=sid, missing_link=concept)
        introduced.update(slide.introduces)
        for claim in slide.claim_ids:
            if claim not in by_claim:
                issue('evidence', 'claim_ids', 'Slide references an unregistered claim.',
                      'Use an existing evidence ID.', slide_id=sid, missing_link=claim)
        if not slide.claim_ids:
            issue('evidence', 'claim_ids', 'Slide message is not linked to any claim.',
                  'Register its basis and link the corresponding claim.', slide_id=sid)
        visual = slide.visual
        key = _VISUALS[slide.kind]
        items = visual.get(key)
        if not isinstance(items, list) or not items:
            issue('visual', f'visual.{key}', 'Missing visual elements.',
                  'Supply the visual elements for this slide kind.', slide_id=sid)
            items = []
        if slide.kind == 'comparison' and len(items) < 2:
            issue('visual', 'visual.columns', 'Comparison needs two alternatives.',
                  'Provide at least two labeled columns.', slide_id=sid)
        if slide.kind == 'code' and not isinstance(visual.get('language'), str):
            issue('visual', 'visual.language', 'Code language missing.', 'Provide the language name.', slide_id=sid)
        unit = visual.get('unit')
        if slide.kind == 'chart' and (not isinstance(unit, str) or not unit.strip()):
            issue('quantity', 'visual.unit', 'The chart has no unit.', 'Name the measured unit.', slide_id=sid)
        ids = []
        linked_quantities = set()
        for claim_id in slide.claim_ids:
            if claim_id in by_claim:
                linked_quantities.update(_quantities(by_claim[claim_id].statement))
        for i, item in enumerate(items):
            where = f'visual.{key}[{i}]'
            if not isinstance(item, dict):
                issue('visual', where, 'Expected a visual element object.', 'Provide its ID and content.', slide_id=sid)
                continue
            identifier = item.get('id')
            label = 'text' if slide.kind == 'code' else 'label'
            if not isinstance(identifier, str) or not identifier.strip():
                issue('visual', where + '.id', 'Visual element lacks an ID.', 'Assign a stable local ID.', slide_id=sid)
            else:
                ids.append(identifier)
            if not isinstance(item.get(label), str) or (label != 'text' and not item[label].strip()):
                issue('visual', where + '.' + label, f'Missing {label}.', 'Provide its display text.', slide_id=sid)
            if 'detail' in item and not isinstance(item['detail'], str):
                issue('visual', where + '.detail', 'Visual detail must be plain text.',
                      'Provide detail as a string.', slide_id=sid)
            if slide.kind == 'chart':
                value = item.get('value')
                try:
                    finite = type(value) in (float, int) and math.isfinite(value)
                except OverflowError:
                    finite = False
                if not finite:
                    issue('quantity', where + '.value', 'Chart value must be a finite number.',
                          'Use a number and the chart’s declared unit.', slide_id=sid)
                elif linked_quantities:
                    shown = _quantities(f'{value} {visual.get("unit", "")}')
                    if shown and not shown.issubset(linked_quantities):
                        issue('quantity', where + '.value', 'Chart quantity is absent from its linked claims.',
                              'Link the numerical claim or correct the plotted value and unit.', slide_id=sid,
                              evidence=f'{value} {visual.get("unit", "")}')
        duplicates(ids, 'visual', 'visual.ids', sid)
        if slide.kind == 'process':
            edges = visual.get('edges')
            if not isinstance(edges, list):
                issue('visual', 'visual.edges', 'Process edges must be explicitly declared.',
                      'Provide a list of directed [from_id, to_id] pairs.', slide_id=sid)
            else:
                seen = set()
                for index, edge in enumerate(edges):
                    target = f'visual.edges[{index}]'
                    if (not isinstance(edge, list) or len(edge) != 2
                            or any(not isinstance(node, str) or node not in ids for node in edge)):
                        issue('visual', target, 'Process edge has an unknown or missing endpoint.',
                              'Use two visible node IDs in source, destination order.', slide_id=sid)
                        continue
                    if tuple(edge) in seen:
                        issue('visual', target, 'Duplicate process edge.', 'Keep the relationship once.', slide_id=sid)
                    seen.add(tuple(edge))
        for index, step in enumerate(slide.steps):
            for ref in step.highlight_ids:
                if ref not in ids:
                    issue('visual', f'steps[{index}].highlight_ids', 'Highlight target does not exist.',
                          'Point the reveal step at an element on this slide.', slide_id=sid, missing_link=ref)
    if brief.duration_minutes:
        target = brief.duration_minutes * 60
        seconds = sum(s.estimated_seconds for s in deck.slides)
        if brief.delivery.notes:
            narration = sum(estimated_minutes(slide.speaker_notes) for slide in deck.slides)
            relative_gap = abs(narration * 60 - target) / target
            if relative_gap > .1:
                short = narration * 60 < target
                problem = max(deck.slides, key=lambda slide: (
                    slide.estimated_seconds - 60 * estimated_minutes(slide.speaker_notes)) * (1 if short else -1))
                issue('duration', 'speaker_notes',
                      f'Narration estimates {narration:.1f} minutes for a {brief.duration_minutes}-minute talk.',
                      'Rehearse the duration; expand or tighten the narration around the largest timing gap.',
                      slide_id=problem.id, severity='error' if relative_gap > .2 else 'warning')
        if abs(seconds - target) > target * .1:
            issue('duration', 'estimated_seconds', f'Slide estimates total {seconds} seconds; target is {target}.',
                  'Adjust the pacing and timed outline to the requested duration.')
    return issues
