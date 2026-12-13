# RoBERTa: A Robustly Optimized BERT Pretraining Approach

Yinhan Liu, Myle Ott, Naman Goyal, Jingfei Du, Mandar Joshi, Danqi Chen, Omer Levy, Mike Lewis, Luke Zettlemoyer and Veselin Stoyanov. arXiv preprint 1907.11692v1, 26 July 2019. DOI 10.48550/arXiv.1907.11692. [Preprint record](https://arxiv.org/abs/1907.11692) · [Paper](https://arxiv.org/pdf/1907.11692)

## Reading scope

These original reading notes paraphrase selected methods and reproduce individual results from Tables 1, 2 and 4. Section and table numbers refer to version 1. The development scores belong to the authors’ experiments.

## Masking and the objective (§§4.1–4.2)

Section 4 fixes a BERT-base architecture. The original BERT preprocessing stage prepared several fixed mask patterns. With dynamic masking, the model receives a newly sampled pattern each time a sequence is presented. The authors describe this as “generate the masking pattern every time” (§4.1). Table 1 compares their two implementations.

| Table 1 condition | SQuAD 2.0 F1 | MNLI matched accuracy (%) |
| --- | ---: | ---: |
| Static masks | 78.3 | 84.3 |
| Dynamic masks | 78.7 | 84.0 |

In Table 2, segment pairs with next sentence prediction (NSP) scored 84.0% on MNLI matched. Packing full sentences without NSP scored 84.7%. Both used BooksCorpus and Wikipedia. The authors report medians over five seeds for Tables 1 and 2. Both the objective and input packing change between the two Table 2 rows.

## Data and training budget (§5, Table 4)

This separate experiment uses a large model. Holding the 8K batch and 100K steps fixed, expanding the corpus from 16 GB to 160 GB raised MNLI matched accuracy from 89.0% to 89.3%. At 160 GB, the 500K-step run reached 90.2%. Corpus sizes here are in bytes. BERT's original paper describes its corpus in words. These large-model rows answer a different question from the base-model ablations.
