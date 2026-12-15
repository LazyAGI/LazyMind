"""Compare first-round source coverage for a mixed PDF set without a model or network.

Run with the directory of local public PDFs as the first argument. Filenames do not
determine identity. Markers are minimal facts checked against physical PDF pages.
A pass requires all anchors from the same eligible page of the right source.
"""
import hashlib
import re
import sys
from pathlib import Path

import fitz

from lazymind.chat.service import document_set_answer as reader

SOURCES = {
    '2205.14135v2': 'ca7f9fda10b90fc05dd291a3accc85e9c1a4a860b99b31928dab03ed3fcb14e4',
    '2307.08691v1': '4aa8935dfacaf6ae8c68f772ca92f730154a0dd0e1bceeb59c7bc56c512d5868',
    '2407.08608v2': '3d05ca102802e6b8ebbae5181efe777b7d258cd75e2fe9cca209efd2f5e6c6cb',
    '2603.05451v1': '7c053b2b45a9d7da93b21f7dbe16ff8a927a9dc7e92537a034ca58a4eb5f10eb',
    '2311.10418v1': '3785ae32daedab678ccf74140fa30bbacba7a14237083f1f13bcbe35c21aee84',
    '2304.03946v1': '27e0fccdda644f1b4f8048171bb01ed826a5a229d691c555df2c82352eed8937',
    '2512.24880v2': 'd849f4709ed29bfb2751f51e24dc836403f31271d1764dddfba0768d326a75d9',
}
CASES = [
    ('FlashAttention 各代端到端训练与内核性能分别报告了哪些数字？请比较 BERT-large 加速、A100 训练利用率、H100 FP16 和 B200 BF16 吞吐。', [
        ('2205.14135v2', [1], ['15%', 'BERT-large', 'MLPerf']),
        ('2307.08691v1', [1, 10, 12], ['225', '72%', 'A100']),
        ('2407.08608v2', [1], ['740', '75%', 'FP16']),
        ('2603.05451v1', [1], ['1613', '71%', 'BF16']),
    ]),
    ('分别说明 FlashAttention-3 在 FP8 的误差降低和 FlashAttention-4 相对 C++ 模板的编译提速。', [
        ('2407.08608v2', [1], ['FP8', '2.6', 'error']),
        ('2603.05451v1', [1, 2, 17], ['20-30', 'compile', 'C++']),
    ]),
    ('DynaPipe 相对 packing 的吞吐提升和 FlexMoE 相对 DeepSpeed 的平均加速及最高加速分别是多少？', [
        ('2311.10418v1', [1, 2], ['4.39', '3.25', 'packing']),
        ('2304.03946v1', [1, 15], ['DeepSpeed', '1.70', '2.10']),
    ]),
    ('mHC 扩展率为四时的额外时间开销和 FlexMoE 对 FasterMoE 的平均提升各是多少？', [
        ('2512.24880v2', [4], ['6.7%', 'expansion rate']),
        ('2304.03946v1', [1, 15], ['FasterMoE', '1.30', '1.45']),
    ]),
]


def covered(passages, pages, markers):
    for page in pages:
        text = ''.join(p.text for p in passages if p.page == page)
        normalized = re.sub(r'\s+', '', text).lower().replace('–', '-')
        if all(m.lower().replace(' ', '') in normalized for m in markers):
            return True
    return False


def evaluate(directory):
    by_hash = {hashlib.sha256(p.read_bytes()).hexdigest(): p for p in directory.glob('*.pdf')}
    papers = {}
    for key, digest in SOURCES.items():
        with fitz.open(by_hash[digest]) as pdf:
            papers[key] = [w for page in pdf for w in reader._windows(page.get_text('text'), page.number + 1)]
    for name, match in [('baseline', reader._rank), ('selected', reader._matches)]:
        hits = total = 0
        for query, checks in CASES:
            limit = min(4, 16 // len(checks))
            for key, pages, markers in checks:
                assert covered(papers[key], pages, markers), (key, markers)
                result = match(papers[key], query, limit=limit)
                ok = covered(result, pages, markers)
                hits += int(ok)
                total += 1
                print(name, key, ok, [p.page for p in result])
        print(name, hits, '/', total)


if __name__ == '__main__':
    evaluate(Path(sys.argv[1]))
