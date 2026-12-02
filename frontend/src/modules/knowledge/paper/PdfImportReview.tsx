import { useEffect, useMemo, useState } from 'react';
import { Alert, Checkbox, Input, Select, type CheckboxChangeEvent } from 'antd';
import { EyeOutlined, FilePdfOutlined, UpOutlined } from '@ant-design/icons';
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
    const [previewOpen, setPreviewOpen] = useState(false);
    const [preview, setPreview] = useState<string>();
    useEffect(() => setAuthorsText(draft.authors.join('; ')), [draft.authors]);
    useEffect(() => {
        if (!previewOpen || !props.file || typeof URL.createObjectURL !== 'function')
            return;
        const url = URL.createObjectURL(props.file);
        setPreview(url);
        return () => { URL.revokeObjectURL(url); setPreview(undefined); };
    }, [props.file, previewOpen]);
    const options = useMemo(() => [
        { value: 'new', label: '作为新论文导入' },
        ...[...props.papers].sort((a, b) => Number(props.candidateIds.includes(b.id)) - Number(props.candidateIds.includes(a.id))).map(paper => ({ value: paper.id, label: `${props.candidateIds.includes(paper.id) ? '候选 · ' : ''}${paper.metadata.title}` })),
    ], [props.papers, props.candidateIds]);
    return <div className="paper-pdf-review">
    <div className="paper-pdf-review-intro"><span className="paper-pdf-review-mark" aria-hidden="true"><FilePdfOutlined/></span><div><strong>{props.file?.name || 'PDF 文件'}</strong><p>只需核对题名和作者，就可以加入论文库</p></div></div>
    {!props.target && props.onMetadataChange && <section className="paper-pdf-metadata-editor" aria-label="修正导入题录">
      <label className="paper-library-import-label">论文题名<Input aria-label="题名" placeholder="输入论文题名" value={draft.title} disabled={metadataDisabled} onChange={(event: { target: { value: string } }) => props.onMetadataChange?.({ ...draft, title: event.target.value })}/></label>
      <label className="paper-library-import-label">作者<Input aria-label="作者（分号分隔）" placeholder="用分号分隔多位作者" value={authorsText} disabled={metadataDisabled} onChange={(event: { target: { value: string } }) => { setAuthorsText(event.target.value); props.onMetadataChange?.({ ...draft, authors: parseAuthorInput(event.target.value) }); }}/></label>
      {!draft.title.trim() && <Alert type="warning" message="题名为空时将使用文件名"/>}
    </section>}
    <label className="paper-library-import-label paper-pdf-review-destination">保存到<Select aria-label="PDF 关联论文" value={props.target?.id || 'new'} options={options} disabled={props.disabled || props.fixedTarget} showSearch optionFilterProp="label" onChange={(value: string) => props.onTargetChange(value === 'new' ? null : value)}/></label>
    {props.metadata.identificationError && <Alert type="warning" showIcon message="题录验证暂未完成，请核对 PDF" description={props.metadata.identificationError}/>}
    {props.conflict ? <Alert type="error" showIcon message="PDF 与当前论文身份不一致" description="请更换文件，或将这份 PDF 作为新论文导入。"/> : props.requiresConfirmation && <Alert type="warning" showIcon message="无法自动确认归属，请核对论文与 PDF"/>}
    {props.file && <div className="paper-pdf-preview-section"><button type="button" aria-expanded={previewOpen} onClick={() => setPreviewOpen(open => !open)}>{previewOpen ? <UpOutlined aria-hidden="true"/> : <EyeOutlined aria-hidden="true"/>}<span>{previewOpen ? '收起 PDF 首页' : '查看 PDF 首页'}</span></button>{previewOpen && preview && <iframe className="paper-pdf-preview" src={`${preview}#page=1&toolbar=0`} title="PDF 首页预览"/>}</div>}
    {!props.conflict && props.requiresConfirmation && <Checkbox checked={props.confirmed} disabled={props.disabled} onChange={(event: CheckboxChangeEvent) => props.onConfirmedChange(event.target.checked)}>我已核对，确认将这份 PDF 添加到{props.target ? `《${props.target.metadata.title}》` : '新论文'}</Checkbox>}
  </div>;
}
