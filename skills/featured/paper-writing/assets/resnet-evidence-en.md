# Deep Residual Learning for Image Recognition

**Paper**　Kaiming He, Xiangyu Zhang, Shaoqing Ren, and Jian Sun. CVPR 2016, pp. 770–778. arXiv:1512.03385.

**Reading scope**　This source note covers Table 2 and its accompanying experimental description in §4.1. The entries below are published aggregate errors. The table has been transposed and all four original values are retained.

| Network | 18 layers | 34 layers |
|---|---:|---:|
| Plain convolutional network | 27.94% | 28.54% |
| Residual network | 27.88% | 25.03% |

**Metric and setting**　ImageNet validation set, ten-crop evaluation, top-1 error. Lower is better. These residual networks use identity shortcuts and zero padding when dimensions increase (option A). At a given depth the shortcuts add no parameters.

**Arithmetic for drafting**　At 34 layers, 28.54 − 25.03 = 3.51 percentage points. Moving from 18 to 34 layers increases error by 0.60 points for the plain network and reduces it by 2.85 points for the residual network. These are differences calculated from the four reported entries.

**Limits of the material**　Table 2 supplies no variation across training runs, confidence intervals, or equivalent measurements on other tasks. The note includes no training log, per-image predictions, or new experiment.

[Original paper, §4.1, Table 2 (PDF)](https://openaccess.thecvf.com/content_cvpr_2016/papers/He_Deep_Residual_Learning_CVPR_2016_paper.pdf) · [arXiv record](https://arxiv.org/abs/1512.03385)
