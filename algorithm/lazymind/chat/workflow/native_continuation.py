"""Advance an unambiguous native continuation without a model planning round.

Core admits the control; the existing session tools enforce versions, inputs,
approval and cancellation. Branch choices still belong to the ChatAgent.
"""
import asyncio
from contextlib import aclosing
from uuid import uuid4

from lazymind.chat.workflow.workflow_manager import _with_terminal_agent_control


async def continue_workflow(tools, delegate):
    bound = {tool.__name__: tool for tool in tools}
    while True:
        frontier = await asyncio.to_thread(bound['get_ready_steps'])
        result = _with_terminal_agent_control({
            **frontier, 'workflow_state': frontier.get('projection') or {},
        })
        control = result.get('_agent_control') or {}
        if control.get('stop'):
            yield 'final', control['final_text']
            return
        # Never choose a branch or rewind a completed step on behalf of the user.
        targets = list(dict.fromkeys(
            (frontier.get('ready_steps') or []) + (frontier.get('continue_steps') or [])
            + (frontier.get('retryable_steps') or [])
        ))
        if len(targets) != 1:
            async with aclosing(delegate()) as stream:
                async for item in stream:
                    yield item
            return
        call_id = str(uuid4())
        yield 'event', {'tag': 'tool_calls', 'tool_calls': [{
            'id': call_id, 'type': 'function',
            'function': {'name': 'advance_step', 'arguments': {'step_ids': targets}},
        }]}
        result = await asyncio.to_thread(bound['advance_step'], targets)
        yield 'event', {'tag': 'tool_results', 'tool_results': [{
            'id': call_id, 'name': 'advance_step', 'result': result,
        }]}
        control = result.get('_agent_control') or {}
        if control.get('stop'):
            yield 'final', control['final_text']
            return
        if result.get('outcome') != 'step_succeeded':
            # A failed execution must not turn into an implicit retry loop.
            yield 'final', '本次执行已停止，请在工作流中查看具体状态和原因。已生成的结果已保留。'
            return
