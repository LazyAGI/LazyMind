"""Replay fixed retrieval cases from authorized PDF IR exports. No network or model calls."""
import argparse
import json
from pathlib import Path

from lazymind.chat.service import paper_answer


def compact(text):
    return ''.join(text.split())


def evaluate(case, directory):
    digest = case['sha256']
    path = directory / f'{digest}.json'
    if not path.exists():
        path = directory / f'{digest[:7]}.json'
    state = json.loads(path.read_bytes())
    doc = paper_answer._evidence_document(state)
    if doc.get('source_sha256') != digest or doc is state['document']:
        raise ValueError(f'{path}: missing evidence regions or wrong source revision')
    fragments = [b for b in doc['blocks'] if b.get('continuation', b.get('id')) == case['block']]
    hits = paper_answer._rank(paper_answer._ir_passages(doc), case['question'], limit=4)
    missing = []
    for page, markers in case['markers'].items():
        for marker in markers:
            if not any(b['page'] + 1 == int(page) and compact(marker) in compact(b['text']) for b in fragments):
                raise ValueError(f"{case['id']}: changed anchor on p.{page}. Review the IR before comparing scores.")
            if not any(h.page == int(page) and compact(marker) in compact(h.text) for h in hits):
                missing.append(marker)
    return {'id': case['id'], 'pages': [h.page for h in hits],
            'chars': sum(len(h.text) for h in hits), 'missing': missing}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('directory', type=Path, help='PDF IR responses with evidence_pages, named by PDF SHA-256')
    args = parser.parse_args()
    cases = json.loads(Path(__file__).with_name('fixtures').joinpath('paper_passage_cases.json').read_bytes())
    results = [evaluate(case, args.directory) for case in cases]
    for result in results:
        print(json.dumps(result, ensure_ascii=False))
    missed = {row['id'] for row in results if row['missing']}
    print(f'{len(results) - len(missed)}/{len(results)} strict, {sum(row["chars"] for row in results)} characters')
    # H08 has equivalent evidence on page 3. Keep it a strict miss until page 2 is retrieved.
    if missed - {'H08'}:
        raise SystemExit('Retrieval regression in ' + ', '.join(sorted(missed - {'H08'})))


if __name__ == '__main__':
    main()
