"""Offline evidence recall on three public papers. No service, index or DB access.

Usage: python scripts/paper_vector_replay.py --model-dir DIR IR1 IR2 IR3
DIR holds tokenizer.json and onnx/model_quantized.onnx (or model_quantized.onnx)
from Xenova/bge-m3 revision 4de13258303883538bd53b696b452bf8099f0858.
Requires Python 3.11+, numpy, onnxruntime and tokenizers. No automatic downloads.
"""
import argparse
import hashlib
import json
import re
import time
from collections import Counter
from pathlib import Path

import numpy as np
import onnxruntime as ort
import tokenizers


if __package__:
    from .paper_evidence_cases import COMPARISONS, CORPUS, QUESTIONS
else:
    from paper_evidence_cases import COMPARISONS, CORPUS, QUESTIONS


def flatten(block):
    parts = [block.get("text"), block.get("latex")]
    for key in ("image", "table"):
        meta = block.get(key) or {}
        parts.extend(meta.get("captions", []))
        for row in meta.get("rows", []):
            parts.append(" | ".join(cell.get("text", "") for cell in row["cells"]))
        parts.extend(meta.get("footnotes", []))
    return "\n".join(s.strip() for s in parts if s and s.strip())


def read_corpus(paths):
    docs = {}
    for path in paths:
        raw = path.read_bytes()
        ir = json.loads(raw)
        pair = ir.get("source_sha256"), hashlib.sha256(raw).hexdigest()
        if pair not in CORPUS.values():
            raise ValueError("Unexpected PDF or changed IR snapshot; review evidence labels first")
        docs[next(k for k, v in CORPUS.items() if v == pair)] = ir["blocks"]
    if docs.keys() != CORPUS.keys():
        raise ValueError("Need all three distinct IR snapshots")
    corpus = {}
    references = {}
    for paper in CORPUS:
        local_ids = {block["id"] for block in docs[paper]}
        for block in docs[paper]:
            key = block["id"][:9]
            if key in corpus:
                raise ValueError("Ambiguous IR ID prefix")
            if text := flatten(block):
                corpus[key] = (paper, block["page"] + 1, text)
                for edge in (block.get("table") or {}).get("related_blocks", []):
                    source = edge["block_id"]
                    if edge["relation"] in ("mention", "caption") and source in local_ids:
                        references.setdefault(source[:9], []).append(key)
    for paper, gold, *_ in QUESTIONS.values():
        for key, page in gold.items():
            if corpus[key][:2] != (paper, page):
                raise ValueError(f"Invalid evidence {key}")
    print("blocks", {p: len(v) for p, v in docs.items()}, "nonempty", Counter(v[0] for v in corpus.values()))
    return corpus, references


def encoder(folder):
    model = folder / "model_quantized.onnx"
    if not model.exists():
        model = folder / "onnx" / model.name
    tokenizer = folder / "tokenizer.json"
    for path, digest in [
        (model, "0826f8c1ab9edf1801db86c61919d4d108e8bfc0b809ec823ad366882ff0b77d"),
        (tokenizer, "6710678b12670bc442b99edc952c4d996ae309a7020c1fa0096dd245c2faf790"),
    ]:
        with path.open("rb") as f:
            if hashlib.file_digest(f, "sha256").hexdigest() != digest:
                raise ValueError(f"Unexpected file: {path.name}")
    tok = tokenizers.Tokenizer.from_file(str(tokenizer))
    tok.no_padding()
    tok.no_truncation()
    options = ort.SessionOptions()
    options.intra_op_num_threads = 4
    options.inter_op_num_threads = 1
    session = ort.InferenceSession(str(model), sess_options=options, providers=["CPUExecutionProvider"])
    print("inputs", [i.name for i in session.get_inputs()],
          "outputs", [(i.name, i.shape) for i in session.get_outputs()])

    def embed(strings, batch_size):
        rows = [x.ids for x in tok.encode_batch(strings)]
        order = sorted(range(len(rows)), key=lambda k: len(rows[k]))
        print("tokens", sum(map(len, rows)), "max", len(rows[order[-1]]), "batch", batch_size)
        result = np.empty((len(rows), 1024), dtype=np.float32)
        started = time.perf_counter()
        for start in range(0, len(order), batch_size):
            batch = order[start:start + batch_size]
            shape = (len(batch), len(rows[batch[-1]]))
            ids = np.full(shape, tok.token_to_id("<pad>"), dtype=np.int64)
            mask = np.zeros_like(ids)
            for i, key in enumerate(batch):
                ids[i, :len(rows[key])] = rows[key]
                mask[i, :len(rows[key])] = 1
            feeds = {"input_ids": ids, "attention_mask": mask, "token_type_ids": np.zeros_like(ids)}
            out = session.run(None, {i.name: feeds[i.name] for i in session.get_inputs()})[0]
            if out.ndim != 3 or out.shape != (*shape, 1024):
                raise ValueError(f"Expected BGE-M3 last hidden states, got {out.shape}")
            result[batch] = out[:, 0, :]
            if start % 128 == 0:
                print("embedded", start + len(batch), "seconds", round(time.perf_counter() - started, 2))
        norm = np.linalg.norm(result, axis=1, keepdims=True)
        if not np.isfinite(norm).all() or (norm == 0).any():
            raise ValueError("Degenerate embedding")
        print("embedding seconds", round(time.perf_counter() - started, 2))
        return result / norm

    return embed


def lexical(texts, questions):
    # Deliberately simple English token BM25 control on English source papers.
    def tokens(text):
        return re.findall(r"[a-z0-9]+", text.lower())

    docs = [Counter(tokens(text)) for text in texts]
    lengths = np.array([sum(doc.values()) for doc in docs])
    weights = 1.2 * (0.25 + 0.75 * lengths / lengths.mean())
    scores = np.zeros((len(questions), len(texts)))
    for i, question in enumerate(questions):
        for word in sorted(set(tokens(question))):
            tf = np.array([doc[word] for doc in docs])
            df = np.count_nonzero(tf)
            idf = np.log1p((len(docs) - df + 0.5) / (df + 0.5))
            scores[i] += idf * 2.2 * tf / (tf + weights)
    return scores


def rank(keys, scores, positive_only=False):
    return [keys[i] for i in np.argsort(-scores, kind="stable") if not positive_only or scores[i] > 0]


def interleave(lists):
    from itertools import zip_longest

    return list(dict.fromkeys(x for row in zip_longest(*lists) for x in row if x))


def fuse(dense, sparse):
    """Equal-weight reciprocal rank fusion. Missing lexical hits get no contribution."""
    scores = Counter()
    for results in (dense, sparse):
        for i, key in enumerate(results, 1):
            scores[key] += 1.0 / (60 + i)
    return sorted(scores, key=scores.get, reverse=True)


def evaluate(name, ordered, corpus):
    # Every requested claim needs a direct answer-bearing block.
    docs = [corpus[key][0] for key in ordered]
    evidence = []
    document = []
    for q in name.split("+"):
        paper, gold, *_ = QUESTIONS[q]
        evidence.append(next((i for i, key in enumerate(ordered, 1) if key in gold), 0))
        document.append(docs.index(paper) + 1 if paper in docs else 0)
    return document, evidence


def report(corpus, dense, sparse, references):
    keys = list(corpus)
    for lang in ("zh", "en"):
        vectors = {q: rank(keys, row) for (q, l), row in dense.items() if l == lang}
        # Post-hoc diagnostic. Keep the original mention and insert its source table
        # immediately after it, counting both against the same result limit.
        linked = {q: list(dict.fromkeys(item for key in order
                                        for item in [key, *references.get(key, [])]))
                  for q, order in vectors.items()}
        words = {q: rank(keys, row, True) for (q, l), row in sparse.items() if l == lang}
        fused = {q: fuse(vectors[q], words[q]) for q in vectors}
        for group, cases in (("single", QUESTIONS), ("multi", COMPARISONS)):
            methods = {"bm25": words, "dense": vectors, "linked": linked, "rrf": fused}
            if group == "multi":
                # Manually rewritten questions. Scope is an oracle control, not automatic routing.
                methods["split"] = {q: interleave([vectors[s] for s in q.split("+")]) for q in cases}
                methods["split_linked"] = {q: interleave([linked[s] for s in q.split("+")]) for q in cases}
                methods["split_rrf"] = {q: interleave([fused[s] for s in q.split("+")]) for q in cases}
                methods["split_scoped"] = {
                    q: interleave([[k for k in vectors[s] if corpus[k][0] == QUESTIONS[s][0]]
                                   for s in q.split("+")]) for q in cases
                }
            for method, answers in methods.items():
                doc_hits = 0
                hits = Counter()
                for q in cases:
                    order = answers[q]
                    docs, evidence = evaluate(q, order, corpus)
                    doc_hits += all(0 < i <= 5 for i in docs)
                    for k in (1, 3, 5, 10):
                        hits[k] += all(0 < i <= k for i in evidence)
                    print("case", lang, method, q, "ranks", evidence,
                          "top", " ".join(f"{corpus[x][0]}:{x}" for x in order[:5]))
                print("summary", lang, group, method, "n", len(cases), "doc@5", doc_hits,
                      "all-evidence@1/3/5/10", *(hits[k] for k in (1, 3, 5, 10)))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--model-dir", type=Path, required=True)
    parser.add_argument("ir", type=Path, nargs=3)
    args = parser.parse_args()
    print("numpy", np.__version__, "onnxruntime", ort.__version__, "tokenizers", tokenizers.__version__)
    corpus, references = read_corpus(args.ir)
    texts = [v[2] for v in corpus.values()]
    queries = {(name, lang): data[i] for name, data in (QUESTIONS | COMPARISONS).items()
               for lang, i in (("zh", -2), ("en", -1))}
    embed = encoder(args.model_dir)
    questions = list(queries.values())
    q_vectors = embed(questions, 1)
    vectors = embed(texts, 8)
    scores = q_vectors @ vectors.T
    report(corpus, dict(zip(queries, scores)), dict(zip(queries, lexical(texts, questions))), references)


if __name__ == "__main__":
    main()
