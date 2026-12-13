# BERT: Pre-training of Deep Bidirectional Transformers for Language Understanding

Jacob Devlin, Ming-Wei Chang, Kenton Lee and Kristina Toutanova. NAACL-HLT, June 2019, pp. 4171–4186. DOI 10.18653/v1/N19-1423. [Publication record](https://aclanthology.org/N19-1423/) · [Paper](https://aclanthology.org/N19-1423.pdf)

## Reading scope

These original reading notes cover the pretraining design in §3.1 and two rows from Table 5 in §5.1 of the published paper. All scores below come from that table.

## What the model learns (§3.1)

BERT selects 15% of WordPiece positions as prediction targets and learns to recover the original tokens from surrounding text. The other task, next sentence prediction (NSP), asks whether the second text span follows the first. Half of the training pairs have a true continuation. Training uses BooksCorpus (800 million words) and English Wikipedia (2.5 billion words).

The authors specify the unit as “15% of all WordPiece tokens” (§3.1, p. 4174).

## Within-paper comparison (§5.1, Table 5, p. 4178)

| Base-model condition | MNLI matched development accuracy (%) |
| --- | ---: |
| Masked language modeling and NSP | 84.4 |
| Masked language modeling alone (No NSP) | 83.9 |

The authors describe the same pretraining data, fine-tuning scheme and hyperparameters for this ablation. The reported gap is 0.5 percentage points in favor of retaining NSP. Table 5 supplies this comparison for the original BERT setup. It does not test changing the way training sequences are packed.
