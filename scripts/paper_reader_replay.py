"""Replay the actual first evidence windows using local IR only, with the chat runtime installed.

python scripts/paper_reader_replay.py IR1 IR2 IR3
Add --additional with the five other IR paths to also evaluate source phrases.
No model or storage calls. This checks numeric coverage, not the correctness of an answer.
"""
import argparse
import hashlib
import json
import re
from pathlib import Path

from lazymind.chat.service.paper_answer import _ir_passages, _rank
if __package__:
    from .paper_evidence_cases import ADDITIONAL_CASES, ADDITIONAL_CORPUS, CORPUS, QUESTIONS
else:
    from paper_evidence_cases import ADDITIONAL_CASES, ADDITIONAL_CORPUS, CORPUS, QUESTIONS


NUMBERS = {
    'peak3': ('740', '75%'), 'peak4': ('1613', '71%'),
    'warp': ('3.538', '4.105', '661', '570'), 'compile': ('55s', '45s', '2.5s', '1.4s'),
    'fp8': ('2.4e-2', '9.1e-3'), 'cta': ('3328', '2688'), 'loss': ('0.021',),
    'math': ('22.0', '26.4', '26.0'), 'gap': ('-0.022', '-0.025', '-0.027'),
}


def load(paths, corpus):
    documents = {}
    for path in paths:
        raw = path.read_bytes()
        doc = json.loads(raw)
        pair = doc.get('source_sha256'), hashlib.sha256(raw).hexdigest()
        if pair not in corpus.values():
            raise ValueError(f'Unknown PDF or IR version in {path.name}')
        key = next(key for key, identity in corpus.items() if identity == pair)
        if key in documents:
            raise ValueError(f'Duplicate input {key}')
        documents[key] = doc
    return documents


def additional(paths):
    docs = load(paths, ADDITIONAL_CORPUS)
    passages = {name: _ir_passages(doc) for name, doc in docs.items()}
    covered = total = 0
    for name, block, page, question, phrases in ADDITIONAL_CASES:
        source, = (b for b in docs[name]['blocks'] if b['id'].startswith(block))
        if source['page'] + 1 != page:
            raise ValueError(f'Wrong source page for {block}')
        windows = _rank(passages[name], question)
        text = '\n'.join(w.text for w in windows if w.page == page)
        ok = all(phrase in text for phrase in phrases)
        print(name, block, 'hit' if ok else 'miss', [w.page for w in windows])
        covered += ok
        total += len(windows)
    print('additional', covered, '/', len(ADDITIONAL_CASES), 'windows', total)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('ir', type=Path, nargs=len(CORPUS))
    parser.add_argument('--additional', type=Path, nargs=len(ADDITIONAL_CORPUS))
    args = parser.parse_args()
    passages = {name: _ir_passages(doc) for name, doc in load(args.ir, CORPUS).items()}
    for tag, index in [('zh', 2), ('en', 3)]:
        covered = 0
        for name, case in QUESTIONS.items():
            windows = _rank(passages[case[0]], case[index])
            pages = set(case[1].values())
            ok = False
            for page in pages:
                text = '\n'.join(w.text for w in windows if w.page == page)
                if all(re.search(r'(?<![\d.])' + re.escape(x).replace('%', r'\s*%') + r'(?!\d|\.\d)', text)
                       for x in NUMBERS[name]):
                    ok = True
                    break
            print(tag, name, 'hit' if ok else 'miss', [w.page for w in windows])
            covered += ok
        print(tag, covered, '/', len(QUESTIONS))
    if args.additional:
        additional(args.additional)


if __name__ == '__main__':
    main()
