"""Authoring and review contracts shared by the explainer, renderer, and persisted runs."""
from typing import Annotated, Literal

from pydantic import AliasChoices, BaseModel, ConfigDict, Field, StringConstraints, field_validator

Text = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1)]
DEFAULT_AUDIENCE = '该专业大学本科已毕业水平'
Kind = Literal['point', 'comparison', 'process', 'case', 'code', 'chart', 'summary']


class Contract(BaseModel):
    model_config = ConfigDict(extra='forbid', allow_inf_nan=False)


class Source(Contract):
    source_id: Text = Field(validation_alias=AliasChoices('source_id', 'id'))
    title: Text
    text: str = Field(max_length=200_000)
    kind: Literal['user', 'paper'] = 'user'
    locators: dict[str, str] = Field(default_factory=dict)

    @field_validator('text')
    @classmethod
    def require_content(cls, text):
        if not text.strip():
            raise ValueError('Source text must contain readable material.')
        return text


class Audience(Contract):
    role: str = ''
    background: str = ''
    knowledge_level: Text = DEFAULT_AUDIENCE
    known: list[Text] = Field(default_factory=list)
    unknown: list[Text] = Field(default_factory=list)

    @field_validator('knowledge_level', mode='before')
    @classmethod
    def default_blank_level(cls, value):
        return DEFAULT_AUDIENCE if value is None or (isinstance(value, str) and not value.strip()) else value


class Delivery(Contract):
    offline: bool = True
    notes: bool = True
    appendix: bool = True


class Brief(Contract):
    topic: Text = Field(max_length=4000)
    purpose: str = ''
    takeaways: list[Text] = Field(default_factory=list)
    audience: Audience = Field(default_factory=Audience)
    style: Literal['auto', 'storytelling', 'overview', 'mechanism', 'decision'] = 'auto'
    duration_minutes: int | None = Field(default=None, gt=0, le=60, strict=True)
    sources: list[Source] = Field(default_factory=list, max_length=8)
    delivery: Delivery = Field(default_factory=Delivery)

    @field_validator('sources')
    @classmethod
    def restrict_supplied_sources(cls, sources):
        if any(s.kind != 'user' or s.source_id == 'current-paper' for s in sources):
            raise ValueError('A paper reference must be attached by the authorized reader.')
        if len({s.source_id for s in sources}) != len(sources):
            raise ValueError('Supplied material IDs must be unique.')
        return sources

    @field_validator('audience', mode='before')
    @classmethod
    def default_blank_audience(cls, value):
        if value is None or isinstance(value, str) and not value.strip():
            return {}
        return value


class Evidence(Contract):
    claim_id: Text
    statement: Text
    evidence_type: Literal['source_fact', 'inference', 'recommendation', 'teaching_example']
    source_id: str = ''
    locator: str = ''
    quote: str = ''
    based_on: list[Text] = Field(default_factory=list)


class Step(Contract):
    text: Text
    highlight_ids: list[Text] = Field(default_factory=list)


class Slide(Contract):
    id: Text
    kind: Kind
    title: Text
    message: Text
    estimated_seconds: int = Field(gt=0)
    requires: list[Text] = Field(default_factory=list)
    introduces: list[Text] = Field(default_factory=list)
    claim_ids: list[Text] = Field(default_factory=list)
    visual: dict
    steps: list[Step] = Field(default_factory=list)
    speaker_notes: Text


class Deck(Contract):
    title: Text
    slides: list[Slide] = Field(min_length=1)
    appendix: str = ''


class Issue(Contract):
    issue_id: Text
    slide_id: str = ''
    severity: Literal['error', 'warning']
    category: Text
    target: Text
    target_kind: Literal['slide', 'evidence'] | None = None
    observation: Text
    missing_link: str = ''
    evidence: str = ''
    suggested_action: Text


class ReviewIssue(Issue):
    # New model reviews must distinguish an incorrect source entry from a page that misuses it.
    target_kind: Literal['slide', 'evidence'] = Field(...)
