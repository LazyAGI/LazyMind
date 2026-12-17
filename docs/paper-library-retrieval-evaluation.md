# 跨文献检索与引用回查

## 验收方法

在普通对话中选择两个有阅读权限的资料库，分别提问和对照提问。记录每条回答所用的资料库、文档、片段和页码。即使两个文档返回同名片段，也要能分别回到原文。显式清空选择后重新进入对话，确认没有恢复默认库。撤销其中一个库的权限后，原对话应保留历史，阻止继续发送，并允许重新检查权限或从空白对话开始。

检查引用时区分三种情况。

- 表格元数据、边界框和原件页码能相互印证时，检查高亮区域。
- 解析段落可能跨页。原件摘要匹配后，用解析页作为起点，继续核对后续页。
- 无法确认位置时，检查引用片段和原文。片段首尾匹配也不能证明某个数值属于某一列。

## 离线回放

在算法环境中将仓库的 `algorithm` 和 `algorithm/lazyllm` 加入 `PYTHONPATH`。以下脚本只使用本地授权样本，仓库不含原件、模型权重或用户数据。

| 命令 | 输入与判据 |
| --- | --- |
| `python scripts/paper_vector_replay.py --model-dir MODEL FA3.json FA4.json mHC.json` | 本地量化 BGE-M3 和三份解析文档。分别统计前五条结果中目标文档与直接证据的命中。 |
| `python scripts/paper_reader_replay.py FA3.json FA4.json mHC.json --additional FlexMoE.json Alpa.json DynaPipe.json DISTFLASHATTN.json CUDAAgent.json` | 输入 document-ir.json，核对版本、数值和原文短语。可以省略整个 additional 参数组。 |
| `python tests/algorithm/chat/evaluate_paper_passages.py IR_DIR` | 八份带 evidence_pages=true 的 PDF IR 响应数据对象，以 PDF 的 SHA-256 加 .json 命名。题目和锚点在 tests/algorithm/chat/fixtures/paper_passage_cases.json。 |

## 既有联调结果与限制

以下为拆分前的离线实验，未在本分支重跑真实语料。三篇论文共 653 个含文字块。中英文各四道跨篇题，直接检索整问各命中一道，人工拆题并融合词法与向量结果后各命中三道。人工拆题使用过失败样本，不能据此估算线上回答质量。

八篇论文的固定题集严格命中 12/13。H08 的出处仍未满足指定页码要求。窗口覆盖原文只是生成前的检查，答案是否正确、引用是否支持结论仍需逐项回查。

## 桌面端回查

在已登录的中文桌面端打开一段已结束的普通资料库对话，确保回答中包含 PDF 定向阅读生成的段落引用。在同一浏览器会话运行 `playwright-cli run-code --filename=frontend/scripts/paper-library-citations.e2e.js`。脚本按文档、版本和解析页去重，点击每条链接，检查新标签的定位提示和页码，再关闭该标签。打开原文可能更新阅读进度。脚本不判断回答是否正确。
