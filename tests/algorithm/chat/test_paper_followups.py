from __future__ import annotations

import pytest
from pydantic import ValidationError

from lazymind.conversation.paper_followups import PaperFollowUps, paper_followups_prompt
from lazymind.conversation.schemas import PaperFollowUpsRequest


def test_prompt_uses_only_current_turn_and_explicit_language():
    request = PaperFollowUpsRequest(
        question='为什么要分块？',
        answer='分块使注意力矩阵不必完整写回显存。',
        language='zh',
    )
    prompt = paper_followups_prompt(request)
    assert '为什么要分块？' in prompt
    assert '分块使注意力矩阵不必完整写回显存。' in prompt
    assert '"language": "zh"' in prompt
    assert 'three distinct next questions' in prompt


@pytest.mark.parametrize('questions', [
    ['同一个问题？', '同一个问题？', '另一问题？'],
    ['只返回两个？', '仍然只有两个？'],
    ['有效问题？', '', '另一个有效问题？'],
])
def test_rejects_unusable_question_sets(questions):
    with pytest.raises(ValidationError):
        PaperFollowUps(questions=questions)
