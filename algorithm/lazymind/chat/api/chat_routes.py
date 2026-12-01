import asyncio
import importlib

from typing import Annotated, Any, Dict, List, Optional, Union

from fastapi import APIRouter, Body, Header, HTTPException, Response
from pydantic import BaseModel
from lazymind.chat.service.chat_request import KNOWLEDGE_EXPLAINER_PROFILE, ChatRequest
from lazymind.chat.runtime_loader import ensure_chat_runtime

router = APIRouter()


class ChatSteerRequest(BaseModel):
    algorithm_id: Optional[str] = None
    conversation_id: str
    run_id: str
    steer_id: str
    input: str


class ChatSteerResponse(BaseModel):
    accepted: bool
    steer_id: str = ''
    code: str = ''
    message: str = ''


async def _chat_service():
    await asyncio.to_thread(ensure_chat_runtime)
    return importlib.import_module('lazymind.chat.service.chat_service')


@router.post('/api/chat/sensitive-check', summary='Check text against the configured sensitive-word list')
async def sensitive_check(payload: Annotated[Dict[str, Any], Body()]):
    service = await _chat_service()
    matched_word = service.check_sensitive_content(str(payload.get('text') or ''))
    return {'passed': matched_word is None, 'matched_word': matched_word}


@router.post('/api/chat/tools', summary='List the tool catalog and Toolkit methods')
async def list_chat_tools(
    response: Response,
    llm_config: Annotated[
        Optional[Dict[str, Any]],
        Body(
            description=(
                'Per-request model configuration. Keys are role names from runtime_models.yaml '
                '(llm, reranker, embed_main), each with its own config dict '
                '{source, model, base_url, api_key, skip_auth}.'
            )
        ),
    ] = None,
    tool_config: Annotated[
        Optional[Dict[str, Union[str, List[str]]]],
        Body(
            description=(
                'Per-request tool credentials. Format: {tool_name: token} or {tool_name: [token, ...]}. '
                'For OAuth2 providers (e.g. feishu) pass a valid, unexpired access token.'
            )
        ),
    ] = None,
    system_mcp_config: Annotated[Optional[List[Dict[str, Any]]], Body()] = None,
    accept_language: Annotated[
        Optional[str],
        Header(
            alias='Accept-Language',
            description=(
                'Optional UI locale. zh and zh-* use zh-CN; en and en-* use en-US. '
                'Missing or unsupported values default to zh-CN.'
            ),
        ),
    ] = None,
):
    from lazymind.chat.service.component import get_all_tool_groups, normalize_tool_locale
    from lazymind.model_config import inject_model_config
    from lazymind.chat.engine.tool_auth import inject_tool_config

    inject_model_config(llm_config)
    inject_tool_config(tool_config)
    locale = normalize_tool_locale(accept_language)
    response.headers['Content-Language'] = locale
    response.headers['Vary'] = 'Accept-Language'
    return {'tool_groups': get_all_tool_groups(locale, system_mcp_config=system_mcp_config or [])}


async def _external_tool_request(payload, token, *, execute=False):
    from lazymind.chat.api.knowledge_search_routes import require_internal_token
    require_internal_token(token)
    await _chat_service()
    from lazymind.chat.service.external_tools import run_external_tools
    from lazymind.chat.service.external_tool_errors import ExternalToolFailure, from_exception
    try:
        return await asyncio.to_thread(run_external_tools, payload, execute=execute)
    except ExternalToolFailure as exc:
        raise HTTPException(status_code=502, detail=exc.detail) from exc
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=from_exception(exc, payload).detail) from exc
    except Exception as exc:
        raise HTTPException(
            status_code=502, detail='tool execution failed without public error details',
        ) from exc


@router.post('/api/chat/tools/external-catalog', summary='List registry tools for the Core gateway')
async def external_tool_catalog(
    payload: Annotated[Dict[str, Any], Body()],
    token: Annotated[Optional[str], Header(alias='X-LazyMind-Internal-Token')] = None,
):
    return await _external_tool_request(payload, token)


@router.post('/api/chat/tools/execute', summary='Execute a registry tool for the Core gateway')
async def execute_chat_tool(
    payload: Annotated[Dict[str, Any], Body()],
    token: Annotated[Optional[str], Header(alias='X-LazyMind-Internal-Token')] = None,
):
    return await _external_tool_request(payload, token, execute=True)


def _require_knowledge_explainer_caller(request: ChatRequest, internal_token: Optional[str]) -> None:
    if request.conversation.agent_profile == KNOWLEDGE_EXPLAINER_PROFILE:
        from lazymind.chat.api.knowledge_search_routes import require_internal_token
        require_internal_token(internal_token)


@router.post('/api/chat/stream', summary='Chat with the knowledge base (streaming)')
async def chat(
    request: Annotated[
        ChatRequest,
        Body(
            description=(
                'Structured chat request grouped by message, conversation, retrieval, '
                'runtime, personalization, agent, and workflow options.'
            )
        ),
    ],
    internal_token: Annotated[Optional[str], Header(alias='X-LazyMind-Internal-Token')] = None,
):
    _require_knowledge_explainer_caller(request, internal_token)
    service = await _chat_service()
    return await service.handle_chat(request)


@router.post('/api/chat/steer', response_model=ChatSteerResponse,
             summary='Add user guidance to an active chat run')
async def steer_chat(
    request: ChatSteerRequest,
    token: Annotated[Optional[str], Header(alias='X-LazyMind-Internal-Token')] = None,
):
    from lazymind.chat.api.knowledge_search_routes import require_internal_token
    from lazymind.chat.engine.agent_runtime.steering import steering_registry

    require_internal_token(token)
    conversation_id = request.conversation_id.strip()
    run_id = request.run_id.strip()
    steer_id = request.steer_id.strip()
    content = request.input.strip()
    if not conversation_id or not run_id or not steer_id or not content:
        raise HTTPException(status_code=400, detail='conversation_id, run_id, steer_id and input are required')
    from lazymind.chat.service.knowledge_management import KnowledgeConfirmationUnavailable

    try:
        accepted, code = await asyncio.to_thread(
            steering_registry.accept, run_id, conversation_id, steer_id, content,
        )
    except KnowledgeConfirmationUnavailable:
        return ChatSteerResponse(
            accepted=False, steer_id=steer_id, code='knowledge_confirmation_unavailable',
            message='Could not settle the pending knowledge confirmation',
        )
    if not accepted:
        return ChatSteerResponse(
            accepted=False, steer_id=steer_id, code=code,
            message='The target response is no longer accepting guidance',
        )
    return ChatSteerResponse(accepted=True, steer_id=steer_id)


@router.post('/api/chat/context-usage', summary='Estimate next-request ChatAgent context usage')
async def context_usage(
    request: Annotated[ChatRequest, Body(description='Same structured request as chat preview.')],
    internal_token: Annotated[Optional[str], Header(alias='X-LazyMind-Internal-Token')] = None,
):
    _require_knowledge_explainer_caller(request, internal_token)
    request.runtime.context_usage_preview = True
    service = await _chat_service()
    return await service.handle_chat(request)


@router.post('/api/chat/context-prompt', summary='Export next-request ChatAgent context')
async def context_prompt(
    request: Annotated[ChatRequest, Body(description='Same structured request as chat preview.')],
    internal_token: Annotated[Optional[str], Header(alias='X-LazyMind-Internal-Token')] = None,
):
    _require_knowledge_explainer_caller(request, internal_token)
    request.runtime.context_prompt_export = True
    service = await _chat_service()
    return await service.handle_chat(request)
