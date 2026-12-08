"""Shared interpretation rules for independent workflow content checks."""

import json
import re


# This is evidence selection, never an acceptance decision. Unknown scopes keep
# visual evidence; only recognized source-check scopes can omit HTML rendering.
_SOURCE_SCOPE = re.compile(
    r'内容|逻辑|事实|计算|算术|公式|数值|数字|合计|总额|金额|字段|链接地址|引用|来源|文字|文案|拼写|语法|'
    r'数据|术语|语义|源码|下载|字节|哈希|'
    r'\b(?:content|logic|facts?|arithmetic|calculations?|formulas?|numbers?|totals?|sums?|amounts?|fields?|'
    r'citations?|sources?|spelling|grammar|data|semantics|source code|schema|'
    r'downloads?|bytes?|hashes?|checksums?)\b', re.I,
)
_SOURCE_CONNECTORS = re.compile(
    r'核对|校对|检查|核验|校验|验证|复核|验收|确认|比较|保持|正确|准确|一致|完整|结果|只|仅|的|与|和|及|中|源|'
    r'\b(?:check|verify|validate|audit|compare|reconcile|preserve|ensure|only|the|and|or|with|from|in|of|'
    r'are|is|be|must|match|matches|correct|accurate|complete|consistent|sourced|html|json)\b', re.I,
)
_VISUAL_OPT_OUT = re.compile(
    r'(?:无需|不需要|不用|不做|不进行|不检查|不验收)(?:任何)?(?:视觉(?:验收|检查|评估)?|截图|排版|样式|布局)'
    r"|\b(?:no need (?:for|to)|do not|don[’']t|without)\s+(?:(?:check|inspect|evaluate)\s+)?"
    r'(?:visual (?:checks?|review|acceptance)|screenshots?|layout checks?)\b', re.I,
)


HTML_EVIDENCE_POLICY = '''The Host selected HTML evidence before this evaluation using the current requirements.
HTML source and structure support content, arithmetic and logic checks without screenshots.
htmlVisualEvidence.status=not_requested means HTML pixels have NOT been inspected, not that visual checks passed.
When pixels are provided, perform the complete required evaluation, not only the visual portion.
Never claim visual acceptance from source alone; absent/insufficient visual evidence remains unknown.
Return the normal independent assessment schema; do not request another screenshot or a separate judging turn.
Screenshots do not prove interaction. Evidence selection is not an approval or an acceptance result.
htmlDownloadEvidence.status=not_requested means download interaction has NOT been tested.
When downloadChecks is present, its downloaded entries record actual browser clicks and downloaded
byte hashes for native inline links in the script/network-disabled sandbox. Compare those hashes
with the requested artifacts; do not confuse them with executor self-report or assume untested
links, scripted controls, network behavior, or other interactions passed.
'''


def _intent_texts(value):
    if isinstance(value, str):
        try:
            document = json.loads(value)
        except ValueError:
            return [value] if value.strip() else []
        if not isinstance(document, dict):
            return [value] if value.strip() else []
        value = document
    if not isinstance(value, dict):
        return []
    # Match the Host's active intent document. IDs, audit history and superseded
    # instructions must not drive evidence selection.
    fields = ('goal', 'deliverable', 'constraints', 'corrections', 'emphasized_points')
    if value.get('version') != 2 and value.get('text'):
        return _intent_texts(value['text'])
    return [text for field in fields for text in (
        value[field] if isinstance(value.get(field), list) else [value.get(field)]
    ) if isinstance(text, str) and text.strip()]


def _evidence_requirements(context: dict) -> list[str]:
    texts = _intent_texts(context.get('intent'))
    for key in ('criteria', 'acceptance_criteria'):
        for criterion in context.get(key) or []:
            text = criterion.get('requirement') if isinstance(criterion, dict) else criterion
            if isinstance(text, str) and text.strip():
                if isinstance(criterion, dict) and criterion.get('id') == 'user_goal' and '用户目标：' in text:
                    text = text.split('用户目标：', 1)[1]
                texts.append(text)
    for requirement in context.get('requirements') or []:
        if requirement.get('kind') != 'inference':
            texts.extend(requirement[key] for key in ('quote', 'meaning') if requirement.get(key))
    for candidate in context.get('reuse') or []:
        texts.extend(_intent_texts(candidate.get('intent')))
        texts.extend((candidate.get('contract') or {}).get('acceptance_criteria') or [])
    return texts


def needs_html_download_evidence(context: dict) -> bool:
    """Collect interaction evidence only for an explicit download requirement."""
    opt_out = re.compile(r'(?:无需|不用|不需要)(?:检查|核验|验证|验收)?下载'
                         r'|\b(?:do not|no need to)\s+(?:check|verify|test)\s+downloads?\b', re.I)
    return any(re.search(r'下载|\bdownloads?\b', opt_out.sub('', text), re.I)
               for text in _evidence_requirements(context))


def needs_html_visual_evidence(context: dict) -> bool:
    """Select pixels from trusted intent/contracts, without another model call."""
    texts = _evidence_requirements(context)
    if context.get('references'):
        return True  # Pinned visual references remain evidence, not filenames.
    scopes = [_VISUAL_OPT_OUT.sub('', text) for text in texts]
    clauses = [clause.strip() for text in scopes for clause in re.split(r'[。！？；;\n]+', text) if clause.strip()]
    for clause in clauses:
        # A single content keyword is not sufficient: "data must fit its box"
        # also needs pixels. Unclassified wording keeps the conservative path.
        remaining = _SOURCE_CONNECTORS.sub('', _SOURCE_SCOPE.sub('', clause))
        if not _SOURCE_SCOPE.search(clause) or re.search(r'[^\W\d_]', remaining):
            return True
    return not clauses


REQUIREMENT_INTERPRETATION = '''Interpret requirements by their ordinary meaning in context,
not by requiring every consequence to be repeated verbatim by the user. Distinguish:
1. Semantic consequences necessary to implement an explicitly requested concept. These
are grounded in that requirement, not new requirements or invented approvals. For example,
a read-only role cannot modify data; that does not authorize deleting existing data.
2. Independent business decisions with multiple materially different valid choices,
such as retention periods, charges, notification channels or treatment of existing records.
Do not invent these choices or present an unconfirmed proposal as a user decision.
An unresolved choice about existing records does not make every behavior of the same
feature unresolved. Identify the exact action, affected objects and condition separately.
Before marking an output unmet for an unconfirmed assumption, cite the source requirement
and the conflicting statement, and explain which independent choice the output invented.
Absence of verbatim user wording alone is not a defect. Evaluate reasonable semantic
consequences against the original requirement, without introducing an extra confirmation gate.
Explicit exceptions and user constraints take precedence over ordinary meaning.
This rule does not prove execution, permissions, consent, external facts or visual quality;
those still require their own evidence. Missing evidence remains unknown.
'''
