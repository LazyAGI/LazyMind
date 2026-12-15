# 普通资料库回归验证

用隔离的测试库准备两个同名文件、一个共享原件和两层目录。另建只读账号。以下是复测步骤与判定条件，自动化测试使用合成数据。

|操作|验收条件|测试文件|
|---|---|---|
|并发上传分片，重复提交完成请求，再送达迟到的分片|已完成的上传不会重新打开。撤销权限后不能继续写入|dataset_upload_test.go|
|复制后模拟部分拒绝、任务延迟和旧回执重放|仅匹配本次提交和目标文档的回执可以推进状态，失败时不发布目标|document_copy_test.go、upload_receipts_test.go|
|删除前模拟事务回滚，再分别删除共享原件和独占原件|回滚后原件可读。共享或来源不明的文件保留，独占原件在提交并确认解除引用后清理|batch_delete_original_test.go、batch_delete_cleanup_test.go|
|目录翻到深页，搜索子文件夹，勾选本页|目录只加载本页元数据。搜索结果显示路径，勾选本页不会选中未展示的子文件|library_page_test.go、KnowledgeTable/index.test.tsx|
|先搜 A 再搜 B，让 B 先返回，随后模拟请求失败并重试|旧响应不能覆盖 B，失败能重试，权限撤销后清除缓存和选择|KnowledgeTable/useDocumentList.test.ts、KnowledgeTable/index.test.tsx|
|预览参考文献，筛选后确认选择，再模拟预览过期|可见隐藏的已选数量，过期后需刷新预览|KnowledgeTable/ReferenceImportPreview.test.tsx|

Go 测试位于 `backend/core/doc`，表格测试位于 `frontend/src/modules/knowledge/pages/detail/components`。外部处理服务的真实响应格式和文件清理时序仍需在隔离部署中联调。
