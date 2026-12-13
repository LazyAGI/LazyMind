"""Lightweight built-in venue review templates for peer_review.

Templates provide high-level focus areas, rating scales, and summary layouts for
major conference/journal families without claiming unverified, year-specific CFP rules.
"""
from __future__ import annotations

from dataclasses import dataclass
import re


@dataclass(frozen=True)
class VenueTemplate:
    id: str
    label: str
    guidance: str


TEMPLATES: dict[str, VenueTemplate] = {
    'general': VenueTemplate(
        id='general',
        label='General Academic Peer Review (通用学术标准)',
        guidance=(
            'Focus: clear research problem & contribution, sound methodology & experimental/empirical '
            'rigor, internal consistency of results & conclusions, adequate literature grounding & '
            'citation accuracy, clear academic structure & expression, and honest discussion of '
            'limitations without assuming a specific conference or journal.\n'
            'Simulated scoring scale (general academic scale, advisory only): Overall Score (1-5), '
            'plus Research Question & Contribution (1-5), Method & Rigor (1-5), Evidence & Analysis '
            '(1-5), Structure & Writing (1-5).\n'
            'Summary subsections (use Simplified Chinese headings unless another language is requested): '
            '### 审稿标准与评审维度（通用学术标准） / ### 模拟评分（仅供参考，不代表实际录用决定） / '
            '### 主要优点（Strengths） / ### 主要不足（Weaknesses） / '
            '### 关键疑问（Questions for Authors） / ### 修订优先级.'
        ),
    ),
    'ml_top_conf': VenueTemplate(
        id='ml_top_conf',
        label='AI/ML Top Conference (NeurIPS / ICML / ICLR style)',
        guidance=(
            'Focus: problem significance & novelty positioning, theoretical/empirical soundness, '
            'strong SOTA baselines & fair comparison settings, component ablations, reproducibility '
            '(hyperparameters, seeds, compute, code/data), and explicit Limitations & Broader Impact.\n'
            'Simulated scoring scale (OpenReview style, advisory only): Overall Rating (1-10), '
            'Confidence (1-5), Soundness (1-4), Presentation (1-4), Contribution (1-4).\n'
            'Summary subsections (use Simplified Chinese headings unless another language is requested): '
            '### 目标标准与评审维度 / ### 模拟评分（OpenReview 风格，仅供参考） / ### Strengths（主要优点） / '
            '### Weaknesses（主要不足） / ### Questions（Rebuttal 核心追问） / '
            '### Limitations & Reproducibility（局限性与可复现性） / ### 修订优先级.'
        ),
    ),
    'nlp_conf': VenueTemplate(
        id='nlp_conf',
        label='NLP Top Conference (ACL / EMNLP / ARR style)',
        guidance=(
            'Focus: linguistic or task motivation, evaluation validity beyond a single benchmark, '
            'qualitative error analysis & human evaluation where needed, data/prompt leakage & fairness, '
            'reproducibility, and explicit Limitations & Ethical Considerations.\n'
            'Simulated scoring scale (ARR style, advisory only): Overall Assessment (1-5), '
            'Soundness (1-5), Excitement/Significance (1-5), Confidence (1-5).\n'
            'Summary subsections (use Simplified Chinese headings unless another language is requested): '
            '### 目标标准与评审维度（ARR 风格） / ### 模拟评分（ARR 量表，仅供参考） / '
            '### Paper Summary & Strengths（论文概括与优点） / ### Weaknesses & Error-Analysis Gaps（不足与误差分析缺口） / '
            '### Questions & Suggestions（提问与建议） / ### Limitations & Ethics（局限性与伦理核查） / ### 修订优先级.'
        ),
    ),
    'cv_conf': VenueTemplate(
        id='cv_conf',
        label='Computer Vision Top Conference (CVPR / ICCV / ECCV style)',
        guidance=(
            'Focus: technical/visual novelty vs. incremental engineering, quantitative SOTA benchmark tables, '
            'thorough ablation of each module, qualitative visual comparisons & failure-case analysis, '
            'runtime/FLOPs/memory efficiency, and cross-dataset generalization.\n'
            'Simulated scoring scale (CV conference style, advisory only): Overall Recommendation '
            '(1-6: Strong Reject to Strong Accept), Technical Quality (1-5), Novelty (1-5), '
            'Experimental & Visual Evidence (1-5), Confidence (1-5).\n'
            'Summary subsections (use Simplified Chinese headings unless another language is requested): '
            '### 目标标准与评审维度 / ### 模拟评分（CV 顶会风格，仅供参考） / ### Strengths（主要优点） / '
            '### Weaknesses（主要不足） / ### Visual, Ablation & Efficiency Audit（可视化、消融与效率评估） / '
            '### Questions for Rebuttal（反驳阶段关键问题） / ### 修订优先级.'
        ),
    ),
    'ieee_acm_trans': VenueTemplate(
        id='ieee_acm_trans',
        label='IEEE / ACM Transactions & Systems Journal',
        guidance=(
            'Focus: archival completeness, formal problem formulation & mathematical/system rigor, '
            'complexity/scalability/overhead analysis, comprehensive related-work positioning, '
            'multi-scenario robustness, self-contained exposition, and IEEE/ACM citation conventions.\n'
            'Simulated scoring scale (archival journal style, advisory only): Simulated Editorial '
            'Recommendation (Accept / Minor Revision / Major Revision / Reject & Resubmit), plus '
            'Originality (1-5), Technical Depth & Rigor (1-5), Experimental Completeness (1-5), '
            'Presentation & Clarity (1-5).\n'
            'Summary subsections (use Simplified Chinese headings unless another language is requested): '
            '### 目标期刊与审稿维度 / ### 模拟编辑建议与分项评分（仅供参考） / '
            '### Contribution & Technical Merits（主要贡献与亮点） / ### Major Technical Concerns（核心技术与理论疑虑） / '
            '### Minor & Presentation Remarks（细节与表达规范） / ### Required Clarifications（需作者重点回复） / ### 修订优先级.'
        ),
    ),
    'nature_science': VenueTemplate(
        id='nature_science',
        label='High-Impact Multidisciplinary Journal (Nature / Science / Cell family)',
        guidance=(
            'Focus: broad cross-disciplinary significance beyond a narrow subfield, conceptual or '
            'mechanistic advance vs. correlation, study design & statistical rigor (sample size, effect '
            'sizes, uncertainty/CIs, controls), data/code availability & ethics disclosure, and crisp '
            'accessible narrative.\n'
            'Simulated scoring scale (high-impact referee style, advisory only): Simulated Editorial '
            'Assessment (Strong Support / Major Revision Needed / Substantive Gap for Venue Tier), plus '
            'Broad Significance (1-5), Conceptual Advance (1-5), Evidence & Statistical Rigor (1-5), '
            'Clarity for Broad Audience (1-5).\n'
            'Summary subsections (use Simplified Chinese headings unless another language is requested): '
            '### 目标期刊与高影响力评审视角 / ### 模拟审稿结论与维度评分（仅供参考） / '
            '### Significance & Key Strengths（科学意义与核心亮点） / '
            '### Major Scientific & Statistical Concerns（关键科学与统计质疑） / '
            '### Reproducibility, Data & Ethics（可复现性、数据与伦理披露） / '
            '### Questions for Authors（核心质询） / ### 修订优先级.'
        ),
    ),
    'medical_clinical': VenueTemplate(
        id='medical_clinical',
        label='Medical / Clinical Journal (NEJM / Lancet / JAMA / BMJ style)',
        guidance=(
            'Focus: clinical relevance & patient/workflow impact, study design & cohort definition '
            '(inclusion/exclusion, confounders, bias control, external validation), statistical reporting '
            '(effect sizes, 95% CIs, calibration/clinical utility, subgroup checks), reporting '
            'transparency, and IRB/ethics & patient privacy disclosure.\n'
            'Simulated scoring scale (clinical journal style, advisory only): Simulated Recommendation '
            '(Minor Revision / Major Revision / Not Ready for Clinical Venue), plus Clinical Importance '
            '(1-5), Study Design & Bias Control (1-5), Statistical Rigor (1-5), '
            'Reporting & Ethics Transparency (1-5).\n'
            'Summary subsections (use Simplified Chinese headings unless another language is requested): '
            '### 目标医学/临床期刊评审标准 / ### 模拟审稿结论与分项评分（仅供参考） / '
            '### Clinical Value & Strengths（临床价值与优势） / '
            '### Methodological, Bias & Statistical Concerns（研究设计、偏倚与统计问题） / '
            '### Ethics, Cohort & Reporting Transparency（伦理、队列与报告透明度） / '
            '### Key Questions for Authors（需作者澄清的关键问题） / ### 修订优先级.'
        ),
    ),
    'chinese_core': VenueTemplate(
        id='chinese_core',
        label='Chinese Core / Top Domestic Journal (CSCD / CSSCI / 中文核心)',
        guidance=(
            'Focus: clear research problem & theoretical/practical value, domestic & international '
            'literature positioning, rigor of theoretical derivation or empirical design & robustness '
            'checks, scholarly Chinese expression (self-contained abstract, consistent terminology, '
            'measured conclusions), and GB/T 7714 citation formatting.\n'
            'Simulated scoring scale (Chinese journal review form, advisory only): Simulated Review '
            'Conclusion (修改后录用 / 大修后复审 / 退修再审 / 暂未达录用门槛), plus 选题价值与创新性 (1-5), '
            '方法与论证严谨性 (1-5), 数据与实证充分性 (1-5), 写作与学术规范性 (1-5).\n'
            'Summary subsections (use Simplified Chinese headings unless another language is requested): '
            '### 目标中文期刊与审稿维度 / ### 模拟审稿结论与分项评分（仅供参考） / '
            '### 论文亮点与学术价值 / ### 主要不足与核心质疑 / '
            '### 学术规范与表达检查（摘要、体例与引用） / ### 重点回复问题 / ### 修订优先级.'
        ),
    ),
}

# Ordered rules: more specific/clinical rules precede broader multidisciplinary rules.
_EXACT_VENUE_RULES: tuple[tuple[str, re.Pattern[str]], ...] = (
    ('medical_clinical', re.compile(
        r'\b(?:nejm|new\s+england\s+journal\s+of\s+medicine|lancet|jama|bmj|jco|jamia|'
        r'npj\s+digital\s+medicine|nature\s+medicine|radiology|circulation|annals\s+of\s+internal\s+medicine)\b'
        r'|医学(?:顶刊|期刊|核心|sci)|临床(?:期刊|杂志|研究期刊)', re.I)),
    ('nlp_conf', re.compile(
        r'\b(?:acl|emnlp|naacl|eacl|coling|colm|tacl|arr|acl\s+rolling\s+review)\b', re.I)),
    ('cv_conf', re.compile(
        r'\b(?:cvpr|iccv|eccv|wacv|bmvc|siggraph|miccai)\b', re.I)),
    ('ml_top_conf', re.compile(
        r'\b(?:neurips|nips|icml|iclr|aaai|ijcai|kdd|aistats|uai)\b', re.I)),
    ('ieee_acm_trans', re.compile(
        r'\b(?:ieee(?:\s+trans(?:actions|\.)?)?|acm\s+trans(?:actions|\.)?|'
        r'tpami|tnnls|tkde|tifs|tsem|tosem|tois|tog|csur|pami|'
        r'ieee\s+(?:tip|tmc|ton|tse|tc|tmi|tcsvt|tvt|iotj))\b', re.I)),
    ('nature_science', re.compile(
        r'\b(?:nature(?:\s+(?:communications|methods|machine\s+intelligence|biotechnology|energy|electronics|'
        r'human\s+behaviour))?|'
        r'science(?:\s+(?:advances|robotics|immunology))?|cell(?:\s+reports)?|pnas|'
        r'national\s+science\s+review)\b', re.I)),
    ('chinese_core', re.compile(
        r'中文核心|北大核心|南大核心|中文顶刊|国内核心|中文期刊|\b(?:cssci|cscd)\b|'
        r'中国科学|科学通报|计算机学报|软件学报|自动化学报|电子学报|通信学报|管理世界|经济研究|中国社会科学|法学研究|教育研究', re.I)),
)

# For free-form requests, require venue context before matching common English words like "nature"/"science"/"cell".
_REQUEST_CONTEXT_NATURE = re.compile(
    r'(?:投|投稿|拟投|按|按照|对标|目标(?:期刊|会议)?|审稿标准|期刊|杂志|\b(?:target\s+venue|for|to|journal|venue|standard|style)\b)'
    r'[^。；;\n]{0,20}\b(nature|science|cell)\b',
    re.I,
)
_SPECIFIC_NATURE = re.compile(
    r'\b(?:nature\s+(?:communications|methods|machine\s+intelligence|biotechnology|energy|electronics|'
    r'human\s+behaviour)|'
    r'science\s+(?:advances|robotics|immunology)|cell\s+reports|pnas|national\s+science\s+review)\b',
    re.I,
)


def match_venue_template(venue: str) -> VenueTemplate | None:
    """Match an isolated target venue name to a built-in lightweight template."""
    text = (venue or '').strip()
    if not text:
        return None
    for template_id, pattern in _EXACT_VENUE_RULES:
        if pattern.search(text):
            return TEMPLATES[template_id]
    return None


def match_venue_in_request(request: str) -> VenueTemplate | None:
    """Detect a built-in venue template mentioned inside a free-form review request."""
    text = (request or '').strip()
    if not text:
        return None
    for template_id, pattern in _EXACT_VENUE_RULES:
        if template_id == 'nature_science':
            if _SPECIFIC_NATURE.search(text) or _REQUEST_CONTEXT_NATURE.search(text):
                return TEMPLATES[template_id]
            continue
        if pattern.search(text):
            return TEMPLATES[template_id]
    return None


def resolve_venue_template(current_request: str = '', target_venue: str = '',
                           review_request: str = '') -> VenueTemplate:
    """Resolve the effective venue template, defaulting to the built-in general template."""
    return (match_venue_in_request(current_request)
            or match_venue_template(target_venue)
            or match_venue_in_request(review_request)
            or TEMPLATES['general'])


def format_venue_guidance(template: VenueTemplate) -> str:
    return f'Built-in venue review template ({template.label}):\n{template.guidance}'
