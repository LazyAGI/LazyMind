# 技能广场中文展示

本次覆盖普通技能广场卡片、只读广场详情、搜索、标签和响应式布局。现有 89 个内置广场技能已补齐中文名称、简介和 79 个标签／分类显示词。已安装技能的编辑与运行、私有云资源及 `SKILL.md` 全文翻译不在本次范围。

## 数据边界

- `name`、`description`、`tags`、UID、文件、版本及包散列仍表示原始技能。安装、升级和模型技能发现继续使用它们。
- `display_name`、`display_description`、`display_locale` 和 `tag_labels` 只供广场展示。`search_text` 提供跨语言检索内容，确保英文界面也能搜索中文名称。
- 标签显示中文 label，筛选和图标仍使用原始 value。
- 卡片对完整中文简介做两行截断；只读详情显示完整简介。界面切换语言时会刷新内置展示缓存。

## 维护内置技能

`skills/builtin-sources.yaml` 中每个普通来源维护独立且唯一的 `presentation_id`。即使更新上游版本导致 UID 变化，也应保留该展示 ID。不要使用可能重复的原始目录 key 代替它。

`skills/marketplace/locales.yaml` 保存中文名称、简介和标签词典：

```yaml
schema_version: 1
locales:
  zh-CN:
    tags:
      research: 研究调研
    skills:
      deep-research:
        name: 深度调研
        description: 针对明确的深度研究需求开展多来源调查、系统比较和综合分析，整理可追溯的研究结论。
```

新增普通技能时同时添加展示 ID、中文文案和所需标签。简介应说明用户能完成什么，避免把面向模型的触发策略直接粘贴到卡片中。保留产品名，依据原包能力写文案。

构建器分别输出原始 `catalog.json` 与独立 `presentation.json`。两种构建模式都会生成展示文件；`--catalog-only` 不为翻译下载远程包。来源缺少 ID、译文缺失或绑定重复会在编译时失败。旧目录没有展示文件时回退原始文案。

## 管理员上架

上架表单要求填写中文展示名称和简介，URL 与 ZIP 导入共用该表单。服务端将它们保存到市场条目的 `display_i18n`，不写入源技能 revision 或 ZIP。旧客户端仍可省略新增字段，已有条目缺少中文时回退原始文案。

管理员编辑接口的 `display_name`、`display_description` 和 `tag_labels` 只更新市场展示资料。原来的 `name`、`description`、`source` 编辑仍表示修改源技能。已安装副本独立存在，不随展示文案修改而改变。

管理员市场搜索在计算总数、分页之前匹配原名、原简介及翻译；内置技能在前端使用同样的双语匹配语义。

新增数据库迁移时，还须使用隔离的 Core schema owner 测试数据库重新计算桌面升级结构指纹，同步 `backend/core/update_format_recipe.go` 和 `local/local-runtime-manager/update-format-v2.json` 的 Core 值。不能跳过或放宽升级校验；新增展示字段同样属于完整数据库结构的一部分。

## 合入主线与自查（2026-12-11）

先合入 `origin/main`（`6b720ae57`），再合入新增的桌面升级主线提交 `0030f51dc`（#1004）后，保留主线已实现的分类分组、跨来源排序、动态列数分页、图标和发布取消／重试行为；中文展示叠加在这些功能上。原先单一推荐标题由主线的分类标题替代，技能总数继续使用实际匹配总量。

自行 review 两遍：第一遍核对构建、包身份、数据持久化、迁移与搜索分页，第二遍核对前端字段传递、语言切换缓存、筛选值、只读详情及真实桌面布局。第二遍修复了传统滚动条造成的 15px 右边缘偏差，以及中间窗口宽度下工具栏与卡片不同的留白规则。

## 验证记录（2026-12-11）

- 前端技能管理目录及相关 API／只读详情的 23 个测试文件、211 项测试通过。
- Go 的 bundler、builtin、market、handler、service、distribution 和完整 migrate 7 个包通过；OpenAPI 展示契约测试通过。本地未配置 PostgreSQL DSN，PostgreSQL 集成测试跳过；SQLite 迁移与完整迁移路径通过。
- Skill lock 验证选择器的 15 项 Python 测试通过。
- 按 CI 相同参数运行 `--verify-lock-artifacts` 通过，校验 132 个内置技能包并生成 52 个精选能力。89 份中文展示全部生成，来源配置除展示 ID 外与主线一致，原 lock 文件字节未变。
- 使用官方 OpenAPI Generator 7.20.0 生成客户端并执行仓库后处理；freshness 检查通过。仅更新技能广场相关契约，未带入其他模块的导出差异。
- Vite 生产构建通过。
- CI 首轮发现新增迁移后的桌面升级 Core 指纹遗漏同步；本地先复现 `data_unknown` 和 `update_bootstrap_invalid`，再从隔离的实际 Core schema owner 数据库重算指纹，同步两端。Core 全部 `TestDesktopUpdate` 与 Local Runtime Manager 完整套件通过，严格的未知结构拒绝测试保留。
- Playwright 在独立组件夹具中加载真实 89 份数据和实际卡片、导航、分类、分页组件。桌面 1440px／1140px 窗口分别为 4／3 列、左右留白均为 24px；1440px 窗口内 760px 嵌入容器为 2 列、左右留白均为 16px。标题与卡片左边缘一致，没有横向溢出。中文搜索正确缩小结果。夹具不代替带账号的完整应用端到端验收，未部署 8090。

![宽桌面窗口](assets/skill-market-localization/desktop-wide.png)

![桌面内的窄容器](assets/skill-market-localization/desktop-embedded.png)

## 主线冲突修复（2026-12-14）

合入 `origin/main` 的 `9f71f6563`，保留 #1090 的安装失败详情与错误状态恢复测试。合并卡片中文展示与主线新增用例，同步标签 API 的测试 mock；迁移目录总数按实际 171 项更新。使用隔离 Core schema owner 数据库重新生成两端指纹 `14641fb23f5e521df3a5e64ad93b09af961e6f5238217096cd4282658c09056a`，不沿用冲突任一侧的旧值。OpenAPI 客户端重新生成并更新缓存。

本地验证：23 个前端测试文件、218 项测试；相关 7 个 Go 包（含修复后完整 migrate）；Core 桌面升级／展示契约；完整 Local Runtime Manager；15 项锁校验选择器测试；OpenAPI freshness；Vite 生产构建均通过。离线构建生成 132 个技能预览、2 个本地包和 52 个精选能力，89 份中文展示齐全；原 lock 字节不变。PostgreSQL 测试因本地无 DSN 跳过，交由本次 CI 验证。
