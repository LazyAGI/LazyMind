"""Check reader links against the passages actually shown in this run."""
import re

from lazymind.chat.service.component.event_translator import AgentEventFrameTranslator
from lazymind.chat.service.paper_answer import Passage

_LINK = re.compile(r'\[([^\]\n]*)\]\((#paper-(?:page|quote)-[^)\n]*)\)')
# A chunk may end anywhere inside the label, delimiter, or URL. Only hold the
# unfinished link, so ordinary answer text remains immediately visible.
_PARTIAL = re.compile(r'\[[^\[\]\n]{0,300}(?:\](?:\([^()\n]{0,2500})?)?$')
_QUOTED = re.compile(r'“([^”]{2,200})”|"([^"]{2,200})"|「([^」]{2,200})」')
_BEFORE_LINK = re.compile(r'(?:' + _QUOTED.pattern + r')[ \t]*$')


class PaperAnswerTranslator(AgentEventFrameTranslator):
    def __init__(self, **kwargs):
        super().__init__(**kwargs)
        self.passages: list[Passage] = []
        self._tail = ''
        self._answer = []

    def _snapshot_model_output(self):
        snapshot = super()._snapshot_model_output()
        snapshot['paper_text'] = (self._tail, len(self._answer))
        return snapshot

    def _restore_model_output(self):
        if self._model_output_checkpoint:
            self._tail, size = self._model_output_checkpoint['paper_text']
            del self._answer[size:]
        super()._restore_model_output()

    def _checked(self, text, prior_chunks=()):
        def replace(match):
            candidates = self.passages
            # On a stream the quote may already be visible while the link is
            # still buffered. Inspect only the nearby text for this citation.
            prefix = text[max(0, match.start() - 240):match.start()]
            for chunk in reversed(prior_chunks):
                if len(prefix) >= 240:
                    break
                prefix = chunk[-(240 - len(prefix)):] + prefix
            quoted = _BEFORE_LINK.search(prefix)
            words = next(filter(None, quoted.groups())) if quoted else ''
            if words:
                candidates = [p for p in candidates if words in p.text]
            for passage in candidates:
                if passage.link.endswith('(' + match[2] + ')'):
                    return passage.link_for(words)
            if words and len({p.link_for(words) for p in candidates}) == 1:
                return candidates[0].link_for(words)
            # Preserve a descriptive link label. An invented page number carries no evidence.
            return '' if re.fullmatch(r'(?:p(?:age)?\.?\s*\d+|第?\s*\d+\s*页|原文)', match[1], re.I) else match[1]
        return _LINK.sub(replace, text)

    def _export_frame(self, frame):
        if delta := frame.get('text'):
            text = self._tail + delta
            partial = _PARTIAL.search(text)
            self._tail = partial[0] if partial else ''
            frame['text'] = self._checked(text[:partial.start()] if partial else text, self._answer)
            if frame['text']:
                self._answer.append(frame['text'])
        return frame

    def feed(self, event):
        if event.get('tag') == 'assistant_message':
            message = event.get('assistant_message') or {}
            if isinstance(message.get('content'), str):
                text = self._checked(message['content'])
                if not message.get('tool_calls'):
                    text += self._source_note(text)
                event = {**event, 'assistant_message': {**message, 'content': text}}
        frames = super().feed(event)
        if event.get('tag') == 'tool_calls':
            self._answer.clear()
            self._tail = ''
        return frames

    def _flush_tail(self):
        if not self._tail:
            return []
        text, self._tail = self._checked(self._tail), ''
        self._answer.append(text)
        return [{'think': None, 'text': text, 'sources': []}]

    def begin_steering_segment(self):
        frames = super().begin_steering_segment() + self._flush_tail()
        self._answer.clear()
        return frames

    def _source_note(self, answer):
        if not answer.strip() or not self.passages:
            return ''
        cited = [p for p in self.passages if p.link in answer]
        quotes = [next(filter(None, match)) for match in _QUOTED.findall(answer)]
        if any(words in p.text and p.link_for(words) in answer for words in quotes for p in self.passages):
            return ''
        # Expose an actual passage separately when the model omitted its source.
        # This excerpt is a reading aid, never a verification of the generated claim.
        passage = next(iter(cited), self.passages[0])
        excerpt = next((line.strip() for line in passage.text.splitlines() if len(line.strip()) > 15), passage.text)
        label = '相关原文' if self.language == 'zh' else 'Related passage'
        return f'\n\n{label} · “{excerpt[:110]}” {passage.link}'

    def finish(self, final_result):
        frames = super().finish(final_result) + self._flush_tail()
        answer = ''.join(self._answer)
        # Some providers deliver the last words only in the completed response.
        # Append just that suffix when the streamed prefix agrees exactly.
        raw = final_result.get('text', '') if isinstance(final_result, dict) else final_result
        complete = self._checked(raw) if isinstance(raw, str) else ''
        suffix = complete[len(answer):] if answer and complete.startswith(answer) else ''
        tail = suffix + self._source_note(answer + suffix)
        if tail:
            frames.append({'think': None, 'text': tail, 'sources': []})
        return frames
