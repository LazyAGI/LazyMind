"""Title generation endpoints."""
import asyncio

from fastapi import APIRouter

from ..conversation_title import generate_title, generate_titles
from ..paper_followups import generate_paper_followups
from ..schemas import BatchTitleRequest, ConversationResult, PaperFollowUpsRequest, TitleRequest

router = APIRouter(prefix='/api/conversation')


@router.post('/title:generate', response_model=ConversationResult)
async def title_generate(request: TitleRequest):
    return await asyncio.to_thread(generate_title, request)


@router.post('/titles:generate', response_model=ConversationResult)
async def titles_generate(request: BatchTitleRequest):
    return await asyncio.to_thread(generate_titles, request)


@router.post('/paper-followups:generate', response_model=ConversationResult)
async def paper_followups_generate(request: PaperFollowUpsRequest):
    return await asyncio.to_thread(generate_paper_followups, request)
