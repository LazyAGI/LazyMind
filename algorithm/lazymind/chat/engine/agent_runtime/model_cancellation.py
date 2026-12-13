"""Carry run cancellation into model requests, independently of model fallback."""
from __future__ import annotations

import copy
import time
from dataclasses import replace

from lazyllm.module import ModuleBase
from lazyllm.module.llms.onlinemodule.base import ModelCallControl
from lazyllm.module.servermodule import LLMBase

from .cancellation import UserCancelledError
from .model_calls import enable_tool_call_stream


class CancellableLLM(ModuleBase, LLMBase):
    def __init__(self, llm, *, cancel_check, attempt_timeout=None, visual_tool_input=None):
        ModuleBase.__init__(self)
        LLMBase.__init__(self, stream=llm.stream, init_prompt=False, type=llm.type,
                         static_params=copy.deepcopy(llm._static_params))
        self._llm = llm
        self._cancel_check = cancel_check
        self._attempt_timeout = attempt_timeout
        self._visual_tool_input = visual_tool_input
        self._steering_interrupt_check = None
        self._prompt = copy.copy(llm._prompt)
        self._formatter = copy.copy(llm._formatter)

    def forward(self, input=None, *args, call_control=None, **kwargs):
        def check_cancel():
            if self._cancel_check(None):
                raise UserCancelledError('stopped during a model request')
            if self._steering_interrupt_check is not None:
                self._steering_interrupt_check()
            return bool(call_control and call_control.cancel_check and call_control.cancel_check())

        control = replace(call_control or ModelCallControl(), cancel_check=check_cancel)
        if self._attempt_timeout is not None:
            deadline = time.monotonic() + self._attempt_timeout
            if control.deadline is not None:
                deadline = min(deadline, control.deadline)
            control = replace(control, deadline=deadline)
        control.check()
        view = self._llm.share(prompt=self._prompt, format=self._formatter, stream=self._stream)
        view._static_params = self._static_params
        view.used_by(self._used_by_moduleid or self._module_id)
        supplier = enable_tool_call_stream(view)
        if self._visual_tool_input and view.type == 'VLM':
            input = self._visual_tool_input(input, supplier)
        result = view(input, *args, call_control=control, **kwargs)
        control.check()
        return result
