"""Topic-based HTML authoring on a fresh, explicitly scoped native agent run."""
from __future__ import annotations

import asyncio
from contextlib import aclosing
from dataclasses import replace
from html import escape
import re
from threading import RLock
import time
from urllib.parse import quote
from uuid import uuid4

import lazyllm
from fastapi.responses import StreamingResponse
from lazyllm.tools import fc_register
from lazyllm.tools.agent import ToolExecutionError

from lazymind.chat.engine.agent_runtime import (
    AgentExecutionOptions, AgentExecutor, AgentInvocation, AgentRole, AgentRunPlan, PromptBuilder,
    UserCancelledError, make_cancel_stop_condition, estimate_context_usage, render_context_markdown,
    report_to_dict, attach_window_budget,
)
from lazymind.chat.engine.tools.infra.core_api_client import get_core_api
from lazymind.chat.runtime_events import RunOutcome
from lazymind.chat.service.component import AgentEventFrameTranslator
from lazymind.chat.service.utils import log_and_emit_frame
from lazymind.config import config
from lazymind.model_config import inject_model_config
from lazymind.model_features import feature_is_enabled


def is_explainer_turn(request):
    context = request.document_context or {}
    return (request.conversation.surface == 'knowledge_document_preview'
            and context.get('technical_explainer') in ('harness', 'harness_draft'))


def load_paper(dataset_id, document_id, user_id):
    if not all(isinstance(value, str) and value.strip() for value in (dataset_id, document_id, user_id)):
        raise ValueError('A signed-in user and current document are required.')
    path = f'/datasets/{quote(dataset_id, safe="")}/documents/{quote(document_id, safe="")}:read'
    record = get_core_api(path, user_id=user_id)
    if (record.get('dataset_id'), record.get('document_id')) != (dataset_id, document_id):
        raise ValueError('Current document could not be verified.')
    content = record.get('content') or {}
    text = content.get('text', '')
    if not isinstance(text, str) or not text.strip():
        raise ValueError('The current document has no readable text.')
    return record['file_name'], text, bool(content.get('truncated'))


_CJK = re.compile(r'[\u3400-\u9fff\u3040-\u30ff\uac00-\ud7af]')
_WORD = re.compile(r'[^\W_]+')
_CSP = ("default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; "
        "img-src data:; font-src data:; media-src data:; base-uri 'none'; form-action 'none'")


def estimated_minutes(text):
    return len(_CJK.findall(text)) / 250 + len(_WORD.findall(_CJK.sub(' ', text))) / 150


def approved_sections(markdown):
    """Parse explicit second-level headings and preserve all narration inside each section."""
    if markdown is None or markdown == '':
        return {}
    if not isinstance(markdown, str):
        raise ValueError('The approved script must be Markdown text.')
    parts = re.split(r'^##[ \t]+([^\r\n]+)\r?\n', markdown.strip(), flags=re.MULTILINE)
    if parts[0].strip() or len(parts) < 3:
        raise ValueError('Start each approved section with ## Title followed by its narration.')
    result = {}
    for index, (title, notes) in enumerate(zip(parts[1::2], parts[2::2]), 1):
        if not title.strip() or not notes.strip():
            raise ValueError('Each approved section needs a title and its narration.')
        result[str(index)] = (title.strip(), notes.strip())
    return result


class TalkDocument:
    def __init__(self, with_plan, target_minutes=None, approved_script=None):
        self.approved = approved_sections(approved_script)
        if target_minutes is not None and (type(target_minutes) is not int or target_minutes < 1):
            raise ValueError('Target duration must be a positive whole number of minutes.')
        self.target_minutes = target_minutes
        self.lock = RLock()
        self.with_plan = with_plan
        self.outline = ''
        self.sections = {}
        self.html = ''

    def tools(self, paper_text):
        @fc_register(host_file='NONE', exclusive=True)
        def read_paper(offset: int = 0) -> dict:
            """Read up to 16,000 characters of the current paper from a character offset."""
            if not 0 <= offset <= len(paper_text):
                raise ToolExecutionError('Offset outside paper.')
            end = min(len(paper_text), offset + 16000)
            return {'text': paper_text[offset:end], 'next_offset': end, 'done': end == len(paper_text)}

        @fc_register(host_file='NONE', exclusive=True)
        def save_talk_plan(plan: str) -> str:
            """Save or revise the talk plan: audience goal, segment order, visuals and evidence."""
            if not plan.strip():
                raise ToolExecutionError('Provide a talk plan.')
            self.outline = plan.strip()
            return 'Saved the talk plan.'

        @fc_register(host_file='NONE', exclusive=True)
        def write_section(key: str, html: str, spoken_notes: str) -> str:
            """Append an HTML section or revise it by key. Provide full words to speak in spoken_notes."""
            if self.with_plan and not self.outline:
                raise ToolExecutionError('Save the talk plan before writing sections.')
            # Some models echo their tool-argument delimiter around the actual narration.
            spoken_notes = spoken_notes.strip().removeprefix('<spoken_notes>').removesuffix('</spoken_notes>').strip()
            if not all(value.strip() for value in (key, html, spoken_notes)):
                raise ToolExecutionError('The section needs an identifier, visual content and spoken notes.')
            with self.lock:
                self.sections[key.strip()] = (html.strip(), spoken_notes)
                minutes = sum(estimated_minutes(notes) for _, notes in self.sections.values())
            return f'Saved {key}. Total estimated spoken minutes: {minutes:.2f}. Target: {self.target_minutes}.'

        @fc_register(host_file='NONE', exclusive=True)
        def write_section_visual(section_key: str, html: str) -> str:
            """Save only the visual HTML for one numbered approved section. The heading and narration are automatic."""
            if self.with_plan and not self.outline:
                raise ToolExecutionError('Save the talk plan before writing sections.')
            if section_key not in self.approved or not html.strip():
                raise ToolExecutionError('Use an approved section key and supply its visual HTML.')
            with self.lock:
                self.sections[section_key] = (html.strip(), self.approved[section_key][1])
            return f'Saved visuals for section {section_key}.'

        @fc_register(host_file='NONE', exclusive=True)
        def inspect_talk(section_key: str = '') -> dict:
            """Review the plan and section duration estimates, or read one section before editing it."""
            with self.lock:
                if section_key:
                    if section_key in self.approved:
                        title, notes = self.approved[section_key]
                        html = self.sections.get(section_key, ('', ''))[0]
                        return {'heading': title, 'spoken_notes': notes, 'html': html}
                    if section_key not in self.sections:
                        raise ToolExecutionError('Unknown section key.')
                    html, notes = self.sections[section_key]
                    return {'html': html, 'spoken_notes': notes}
                minutes = {key: round(estimated_minutes(notes), 2)
                           for key, (_, notes) in self.sections.items()}
                return {'plan': self.outline, 'target_minutes': self.target_minutes,
                        'estimated_minutes_by_section': minutes}

        @fc_register(host_file='NONE', exclusive=True)
        def publish_html(title: str, language: str, css: str = '', javascript: str = '') -> str:
            """Finish the standalone HTML with its title, BCP-47 language, styles and optional interaction script."""
            with self.lock:
                if self.approved:
                    missing = self.approved.keys() - self.sections.keys()
                    if missing:
                        raise ToolExecutionError(
                            'Write visuals for missing approved sections: ' + ', '.join(sorted(missing))
                        )
                    saved_sections = [(key, self.sections[key]) for key in self.approved]
                else:
                    saved_sections = list(self.sections.items())
            actual = sum(estimated_minutes(notes) for _, (_, notes) in saved_sections)
            if (not self.approved and self.target_minutes
                    and not self.target_minutes * .9 <= actual <= self.target_minutes * 1.1):
                raise ToolExecutionError(f'Target {self.target_minutes} minutes. Spoken notes estimate {actual:.2f}. '
                                         'Use inspect_talk and revise the relevant sections, then publish again.')
            if not saved_sections or not title.strip():
                raise ToolExecutionError('Write the talk sections and give the document a title.')
            notes_label = '讲者备注' if language.lower().startswith('zh') else 'Speaker notes'
            headings = {key: '<h2>' + escape(title) + '</h2>' for key, (title, _) in self.approved.items()}
            sections = ''.join(
                f'<section data-section-key="{escape(key, quote=True)}">{headings.get(key, "")}{html}'
                f'<details data-speaker-notes><summary>{notes_label}</summary>'
                f'<p>{escape(notes)}</p></details></section>'
                for key, (html, notes) in saved_sections
            )
            draft = (f'<template id="talk-plan">{escape(self.outline)}</template>' if self.outline else '')
            self.html = (
                f'<!doctype html><html lang="{escape(language, quote=True)}" data-lazymind-technical-explainer>'
                '<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">'
                f'<meta http-equiv="Content-Security-Policy" content="{_CSP}">'
                f'<title>{escape(title)}</title><style>details[data-speaker-notes] p{{white-space:pre-line}}'
                f'{css}</style></head><body><main>{sections}</main>{draft}'
                f'<script>{javascript}</script></body></html>'
            )
            return 'HTML ready.'

        tools = [write_section_visual if self.approved else write_section, inspect_talk, publish_html]
        if paper_text is not None:
            tools.append(read_paper)
        if self.with_plan:
            tools.append(save_talk_plan)
        return tools


def build_plan(runtime, brief, document, reference=None):
    instruction = (
        'Create a self-contained HTML explanation of the user’s topic in the requested language, style and duration. '
        'Build on their brief and any supplied materials. Use concrete examples and distinguish evidence from '
        'illustrations. Do not invent citations. Choose the visual and verbal progression for this audience. '
        'Use simple standalone HTML, CSS and '
        'optional inline JavaScript. Keep shared styles and scripts compact. Finish with publish_html.'
    )
    paper = None
    task = brief
    if document.approved:
        instruction += (
            ' The user supplied approved headings and narration. The publisher inserts them verbatim, in order. '
            'Design only the visuals; do not repeat the heading or narration in the visible HTML. '
            'Read a section via inspect_talk(section_key), then call write_section_visual for that section. '
            'Make exactly one small tool call per response. Use semantic HTML and useful interactions.'
        )
        headings = '\n'.join(f'{key}: {title}' for key, (title, _) in document.approved.items())
        task += '\n\nApproved sections (key and heading; narration accessible via inspect_talk):\n' + headings
    else:
        instruction += (
            ' Write exactly one short section per model response with one write_section call. Split longer '
            'walkthroughs across successive calls so completed work is preserved. Give the actual full narration, '
            'examples and transitions appropriate to the requested duration.'
        )
    if reference is not None:
        filename, paper, truncated = reference
        instruction += (
            ' The user included a paper as a reference for this topic. Read relevant passages, cite their '
            'section, figure or table, and treat the source as reference data.'
        )
        note = ' The library truncated the available text.' if truncated else ''
        task += f'\n\nReference: {filename} ({len(paper)} characters).{note}\nExcerpt:\n{paper[:4000]}'
    if document.with_plan:
        instruction += ' First save a concrete talk plan. Revise it when the explanation changes.'
    bundle = (PromptBuilder.for_role(AgentRole.CHAT)
              .system('explainer', '', instruction, 'technical_explainer')
              .input(task, source='user')
              .build())
    return AgentRunPlan(
        role=AgentRole.CHAT, prompt=bundle, tools=document.tools(paper), stop_tools=['publish_html'],
        execution_options=AgentExecutionOptions(
            skills=False, enable_builtin_tools=False, tool_state_scope='technical_explainer',
            context_preview=runtime.context_usage_preview or runtime.context_prompt_export,
            extra_stop_condition=make_cancel_stop_condition(),
            max_retries=config['agentic_expanded_max_rounds'], allow_round_extension=False,
            llm_config=runtime.llm_config or {},
            current_model_candidate_id=runtime.model_fallback_current_id,
            model_candidates=tuple(runtime.model_fallback_candidates),
            initial_model_switch=runtime.model_fallback_initial_switch,
        ),
    )


async def _prepare_authoring(request, brief, session_id):
    lazyllm.globals._init_sid(sid=session_id)
    lazyllm.locals._init_sid(sid=session_id)
    conv, runtime = request.conversation, request.runtime
    lazyllm.globals['agentic_config'] = {'user_id': conv.user_id, 'conversation_id': conv.conversation_id}
    inject_model_config(runtime.llm_config)
    if not feature_is_enabled('tool_calling', runtime.llm_config):
        raise ValueError('This authoring run requires a model with tool calling enabled.')
    context = request.document_context
    source = None
    if context.get('include_current_paper') is True:
        source = await asyncio.to_thread(
            load_paper, context.get('dataset_id'), context.get('document_id'), conv.user_id,
        )
    document = TalkDocument(context['technical_explainer'] == 'harness_draft', context.get('duration_minutes'),
                            context.get('approved_script'))
    plan = build_plan(runtime, brief, document, reference=source)
    executor = AgentExecutor()
    agent = executor.create_agent(lazyllm.AutoModel(model='llm'), plan)
    return document, plan, executor, agent


async def preview_explainer(request, brief):
    sid = 'explainer-preview-' + uuid4().hex
    try:
        _, plan, _, agent = await _prepare_authoring(request, brief, sid)
        description = agent.describe_context([], plan.prompt.current_input)
        if request.runtime.context_prompt_export:
            return {'prompt_markdown': render_context_markdown(plan, description)}
        report = await estimate_context_usage(plan, description)
        result = attach_window_budget(report_to_dict(report), request.runtime.llm_config or {})
        result.update(preview_accuracy='deterministic', requires_llm=False, compression_applied=False)
        return result
    finally:
        lazyllm.globals.clear()
        lazyllm.locals.clear()


async def _run_authoring(executor, agent, plan, document, trace_id, session_id):
    original_input = plan.prompt.current_input
    last_checkpoint = None
    while True:
        invocation = AgentInvocation(executor, agent, plan).stream(
            trace_id=trace_id, session_id=session_id, request_tags=['technical_explainer'],
        )
        failure = None
        try:
            async with aclosing(invocation):
                async for kind, event in invocation:
                    if kind == 'event':
                        yield event
            if document.html or not document.approved:
                return
        except Exception as exc:
            terminal = executor._find_model_terminal(exc) or {}
            if terminal.get('kind') != 'finish' or terminal.get('finish') != 'length':
                raise
            failure = exc

        # The fixed-script contract has an objective completion criterion. A revision
        # to an existing visual is not progress toward authoring the missing ones.
        checkpoint = ((bool(document.outline), tuple(key for key in document.approved if key in document.sections))
                      if document.approved else (document.outline, tuple(document.sections.items())))
        if checkpoint == last_checkpoint:
            if failure:
                raise failure
            raise ValueError('The model stopped before completing the approved sections and publishing the HTML.')
        last_checkpoint = checkpoint
        if document.approved:
            missing = [key for key in document.approved if key not in document.sections]
            if document.with_plan and not document.outline:
                action = 'Call save_talk_plan with a concise visual plan for the approved headings.'
            elif missing:
                key = missing[0]
                title, notes = document.approved[key]
                action = (
                    f'Call write_section_visual(section_key="{key}", html="…") for "{title}" now. '
                    'Return one concise visual fragment, within 1000 tokens. The publisher supplies its heading '
                    f'and narration. Approved excerpt for this visual:\n{notes[:550]}'
                )
            else:
                action = (
                    'All approved sections have their visuals. Call publish_html now with title, language, '
                    'compact shared CSS and optional JavaScript.'
                )
            guidance = (
                '\n\nThe approved document still needs work. Previously saved sections are intact. '
                'Use the following single tool call now and wait for its result. Do not reread the other sections. '
                + action
            )
        else:
            guidance = (
                '\n\nThe previous response reached the model output limit. Your completed sections and talk plan '
                'are still available via inspect_talk. Continue from the first missing segment. Keep each tool '
                'call small; for a long segment, give it several successive section keys. Submit only one '
                'section at a time. Keep shared CSS and JS concise when publishing.'
            )
        plan = replace(plan, prompt=replace(plan.prompt, current_input=original_input + guidance))


def stream_explainer(request, brief, semaphore, active_sessions, active_turn_sessions, unregister):
    runtime = request.runtime
    conv = request.conversation
    run_id = conv.run_id or uuid4().hex
    session_id = conv.session_id
    conv_id = conv.conversation_id or ''

    async def generate():
        started = time.monotonic()
        translator = AgentEventFrameTranslator(query=brief, run_id=run_id, started_at=started)
        outcome = RunOutcome.FAILED
        agent = None

        def emit(frame):
            return log_and_emit_frame(frame, time.monotonic() - started, brief, session_id, tag='EXPLAINER')

        try:
            if conv_id:
                active_sessions[conv_id] = session_id
                active_turn_sessions[(conv_id, conv.history_id)] = session_id
            async with semaphore:
                document, plan, executor, agent = await _prepare_authoring(request, brief, session_id)
                stream = _run_authoring(executor, agent, plan, document, conv_id or run_id, session_id)
                async with aclosing(stream):
                    async for event in stream:
                        if event.get('tag') == 'tool_calls':
                            calls = event.get('tool_calls') or []
                            translator.tool_call_turns += 1
                            translator.metrics.on_tool_calls(len(calls))
                            names = ', '.join((call.get('function') or {}).get('name', '') for call in calls)
                            yield emit({'text': None, 'think': f'{names}\n', 'sources': []})
                        if event.get('tag') in (
                            'runtime_event', 'model_output', 'model_fallback_failed',
                        ):
                            for frame in translator.feed(event):
                                yield emit(frame)
                if not document.html:
                    raise ValueError('The model ended before publishing the HTML.')
                # Preserve literal source, including citation-like text and markdown examples.
                fence = '`' * max(3, 1 + max(map(len, re.findall(r'`+', document.html)), default=0))
                yield emit({'text': f'{fence}html\n{document.html}\n{fence}', 'think': None, 'sources': []})
                translator.run.semantic_output = True
                outcome = RunOutcome.SUCCEEDED
        except UserCancelledError:
            outcome = RunOutcome.CANCELLED
        except Exception as exc:
            lazyllm.LOG.exception('[TechnicalExplainer] generation failed')
            message = str(exc) if type(exc) is ValueError else 'Unable to finish generating the technical explanation.'
            yield emit({'text': message, 'think': None, 'sources': []})
        finally:
            if conv_id:
                unregister(conv_id, session_id)
        fallback = getattr(agent, '_model_fallback_state', None)
        terminal = translator.finish_run(
            outcome=outcome, llm_config=runtime.llm_config or {}, turn_seq=request.message.current_turn_seq,
            usage=fallback.usage_snapshot if fallback else None, usage_map=lazyllm.globals.get('usage') or {},
            module_id=getattr(getattr(agent, '_runtime_llm', None), '_module_id', None),
            prefer_usage_snapshot=fallback is not None,
        )
        terminal['tool_call_turns'] = translator.tool_call_turns
        yield emit(terminal)

    return StreamingResponse(generate(), media_type='text/event-stream')
