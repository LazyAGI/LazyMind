"""Fixed workflow execution rules and package-pinned execution budgets."""
from __future__ import annotations
import asyncio
from dataclasses import dataclass
from typing import Any, AsyncIterator


WORKFLOW_EDIT_SCOPE_POLICY = (
    'Edit scope: the current user request overrides broad step defaults. '
    'For a named section/paragraph/page, read the existing artifact first and change only '
    'that target; preserve all other content, formatting, page count and order. '
    'In main Chat, for a text/Markdown-only edit use patch_artifact_text with a unique exact excerpt, '
    'without rewinding steps; do not replace or regenerate other sections. '
    'For a composite resolve the target using current 1-based sort_order and selected '
    'artifact identity; list_index is a stable ID, NOT page number minus one. '
    'Explicit page/section numbers override UI focus; focus only resolves "this page". '
    'For linked composites preserve alignment across outline, prompts, images, slides and notes. '
    'In main Chat, for a pure page move/swap call reorder_artifact_pages directly with all linked lists; '
    'do not rewind or regenerate any step. '
    'Insert/delete/reorder whole pages together; do not confuse removing a bullet with deleting '
    'a page. Regenerate only requested pages. Never recreate the entire deck for a local edit. '
    'A request saying only edit the outline/section is a stop boundary: do not automatically '
    'regenerate downstream outputs. Report which outputs changed and which need regeneration. '
)


@dataclass(frozen=True)
class ExecutionPolicy:
    rounds: int
    timeout: int
    calls: dict[str, int]


def policy_for(params: dict[str, Any]) -> ExecutionPolicy | None:
    limits = (params.get('workflow_runtime') or {}).get('execution_limits') or {}
    value = limits.get(params.get('step_id'))
    if value is None:
        return None
    rounds, timeout = int(value['rounds']), int(value.get('timeout', 0))
    calls = dict(value.get('tool_calls') or {})
    if (
        not 1 <= rounds <= 64
        or not 0 <= timeout <= 3600
        or any(not isinstance(v, int) or not 1 <= v <= 100 for v in calls.values())
    ):
        raise ValueError('Invalid package execution limits')
    return ExecutionPolicy(rounds, timeout, calls)


async def bounded_frames(frames: AsyncIterator[str], params: dict[str, Any], stop) -> AsyncIterator[str]:
    policy = policy_for(params)
    try:
        if policy is None or policy.timeout == 0:
            async for frame in frames:
                yield frame
        else:
            async with asyncio.timeout(policy.timeout):
                async for frame in frames:
                    yield frame
    except TimeoutError as exc:
        stop()
        raise RuntimeError(f'WORKFLOW_STEP_TIMEOUT: {params.get("step_id")} exceeded its declared timeout') from exc
    finally:
        await frames.aclose()
