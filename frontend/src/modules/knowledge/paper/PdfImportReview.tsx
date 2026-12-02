import { useEffect, useMemo, useState } from 'react';
import { Alert, Checkbox, Input, Select, type CheckboxChangeEvent } from 'antd';
import { parseAuthorInput, type PaperMetadata, type PaperRecord } from './model';
import type { PdfPaper } from './pdfAssociation';
interface Props {
    metadata: PdfPaper;
    draftMetadata?: PaperMetadata;
    onMetadataChange?: (metadata: PaperMetadata) => void;
    target?: PaperRecord;
    papers: PaperRecord[];
    candidateIds: string[];
    file?: File;
    fixedTarget: boolean;
    conflict: boolean;
    requiresConfirmation: boolean;
    confirmed: boolean;
    disabled: boolean;
    metadataReadOnly?: boolean;
    onTargetChange: (paperId: string | null) => void;
    onConfirmedChange: (confirmed: boolean) => void;
}
export default function PdfImportReview(props: Props) {
    const draft = props.draftMetadata || props.metadata.metadata;
    const metadataDisabled = props.disabled || props.metadataReadOnly;
    const [authorsText, setAuthorsText] = useState(draft.authors.join('; '));
    const [preview, setPreview] = useState<string>();
    useEffect(() => setAuthorsText(draft.authors.join('; ')), [draft.authors]);
    useEffect(() => {
        if (!props.file || typeof URL.createObjectURL !== 'function')
            return;
        const url = URL.createObjectURL(props.file);
        setPreview(url);
        return () => { URL.revokeObjectURL(url); setPreview(undefined); };
    }, [props.file]);
    const options = useMemo(() => [
        { value: 'new', label: '作为新论文导入' },
        ...[...props.papers].sort((a, b) => Number(props.candidateIds.includes(b.id)) - Number(props.candidateIds.includes(a.id))).map(paper => ({ value: paper.id, label: `${props.candidateIds.includes(paper.id) ? '候选 · ' : ''}${paper.metadata.title}` })),
    ], [props.papers, props.candidateIds]);
    return <div className="paper-pdf-review">
    <label className="paper-library-import-label">导入位置<Select aria-label="PDF 关联论文" value={props.target?.id || 'new'} options={options} disabled={props.disabled || props.fixedTarget} showSearch optionFilterProp="label" onChange={(value: string) => props.onTargetChange(value === 'new' ? null : value)}/></label>
    {!props.target && props.onMetadataChange && <section className="paper-pdf-metadata-editor" aria-label="修正导入题录">
      <h4>确认题录</h4>
      <label className="paper-library-import-label">题名<Input aria-label="题名" placeholder="待补全" value={draft.title} disabled={metadataDisabled} onChange={(event: { target: { value: string } }) => props.onMetadataChange?.({ ...draft, title: event.target.value })}/></label>
      <label className="paper-library-import-label">作者（分号分隔）<Input aria-label="作者（分号分隔）" placeholder="待补全" value={authorsText} disabled={metadataDisabled} onChange={(event: { target: { value: string } }) => { setAuthorsText(event.target.value); props.onMetadataChange?.({ ...draft, authors: parseAuthorInput(event.target.value) }); }}/></label>
      {!draft.title.trim() && <Alert type="warning" message="题名为空时将使用文件名"/>}
    </section>}
    {props.metadata.identificationError && <Alert type="warning" showIcon message="题录验证暂未完成，请核对 PDF" description={props.metadata.identificationError}/>}
    {props.conflict ? <Alert type="error" showIcon message="PDF 与当前论文身份不一致" description="请更换文件，或将这份 PDF 作为新论文导入。"/> : props.requiresConfirmation && <Alert type="warning" showIcon message="无法自动确认归属，请核对论文与 PDF"/>}
    {preview && <iframe className="paper-pdf-preview" src={`${preview}#page=1&toolbar=0`} title="PDF 首页预览"/>}
    {!props.conflict && props.requiresConfirmation && <Checkbox checked={props.confirmed} disabled={props.disabled} onChange={(event: CheckboxChangeEvent) => props.onConfirmedChange(event.target.checked)}>我已核对，确认将这份 PDF 添加到{props.target ? `《${props.target.metadata.title}》` : '新论文'}</Checkbox>}
  </div>;
}
