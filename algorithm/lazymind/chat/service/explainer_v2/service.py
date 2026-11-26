"""Reader-chat adapter for the independently scoped v2 presentation harness."""
import asyncio
import re
import time
from uuid import uuid4

import lazyllm
from fastapi.responses import StreamingResponse

from lazymind.chat.engine.agent_runtime import UserCancelledError
from lazymind.chat.runtime_events import RunOutcome
from lazymind.chat.service.component import AgentEventFrameTranslator
from lazymind.chat.service.utils import log_and_emit_frame
from lazymind.model_config import inject_model_config
from lazymind.model_features import feature_is_enabled
from .harness import generate
from .models import Brief


def is_v2_turn(request):
    return (request.conversation.surface == 'knowledge_document_preview'
            and (request.document_context or {}).get('technical_explainer') == 'harness_v2')


def preview(request):
    context = request.document_context or {}
    brief = context.get('explainer_brief')
    normalized = Brief.model_validate(brief).model_dump() if brief else None
    return {'requires_llm': False, 'preview_accuracy': 'staged',
            'brief': normalized, 'stages': ['evidence', 'outline', 'slides', 'review', 'render', 'browser', 'repair'],
            'note': '每阶段构建独立上下文，实际材料与页面随运行确定。'}


def stream(request, query, semaphore, active_sessions, active_turn_sessions, unregister):
    conv = request.conversation
    session_id = conv.session_id
    run_id = conv.run_id or uuid4().hex

    async def body():
        started = time.monotonic()
        translator = AgentEventFrameTranslator(query=query, run_id=run_id, started_at=started)
        outcome = RunOutcome.FAILED
        queue = asyncio.Queue()
        task = None

        async def notify(frame):
            await queue.put(frame)

        async def author():
            try:
                return await generate(request, notify=notify)
            finally:
                await queue.put(None)

        def emit(frame):
            return log_and_emit_frame(frame, time.monotonic() - started, query, session_id, tag='EXPLAINER_V2')

        try:
            lazyllm.globals._init_sid(sid=session_id)
            lazyllm.locals._init_sid(sid=session_id)
            lazyllm.globals['agentic_config'] = {'user_id': conv.user_id, 'conversation_id': conv.conversation_id}
            inject_model_config(request.runtime.llm_config)
            if not feature_is_enabled('tool_calling', request.runtime.llm_config):
                raise ValueError('当前模型需要支持工具调用才能生成 v2 讲解。')
            if conv.conversation_id:
                active_sessions[conv.conversation_id] = session_id
                active_turn_sessions[(conv.conversation_id, conv.history_id)] = session_id
            async with semaphore:
                task = asyncio.create_task(author())
                while True:
                    frame = await queue.get()
                    if frame is None:
                        break
                    # Nested model stages are private diagnostics, not independent chat runs.
                    if 'runtime_event' not in frame:
                        yield emit(frame)
                result = await task
                html = result['html']
                fence = '`' * max(3, max((len(x) for x in re.findall(r'`+', html)), default=0) + 1)
                yield emit({'text': f'{fence}html\n{html}\n{fence}', 'think': None, 'sources': []})
                translator.run.semantic_output = True
                outcome = RunOutcome.SUCCEEDED
        except UserCancelledError:
            outcome = RunOutcome.CANCELLED
        except asyncio.CancelledError:
            if task:
                task.cancel()
                try:
                    await task
                except (asyncio.CancelledError, UserCancelledError):
                    pass
            raise
        except Exception as exc:
            lazyllm.LOG.error(f'[ExplainerV2] {type(exc).__name__}')
            message = str(exc) if isinstance(exc, ValueError) else '生成尚未完成，检查记录已保留。'
            yield emit({'text': message, 'think': None, 'sources': []})
        finally:
            if task and not task.done():
                task.cancel()
                try:
                    await task
                except (asyncio.CancelledError, UserCancelledError):
                    pass
            if conv.conversation_id:
                unregister(conv.conversation_id, session_id)
        yield emit(translator.finish_run(
            outcome=outcome, llm_config=request.runtime.llm_config or {},
            turn_seq=request.message.current_turn_seq, usage_map=lazyllm.globals.get('usage') or {},
        ))

    return StreamingResponse(body(), media_type='text/event-stream')
