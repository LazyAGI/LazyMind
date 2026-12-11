import { useEffect, useState } from 'react';
import { Alert, Checkbox, Input, type CheckboxChangeEvent } from 'antd';
import { EyeOutlined, FilePdfOutlined, UpOutlined } from '@ant-design/icons';
import { parseAuthorInput, type PaperMetadata, type PaperRecord } from './model';
import type { PdfPaper } from './pdfAssociation';
interface Props {
    metadata: PdfPaper;
    draftMetadata?: PaperMetadata;
    onMetadataChange?: (metadata: PaperMetadata) => void;
    target?: PaperRecord;
    file?: File;
    conflict: boolean;
    requiresConfirmation: boolean;
    confirmed: boolean;
    disabled: boolean;
    metadataReadOnly?: boolean;
    onConfirmedChange: (confirmed: boolean) => void;
}
export default function PdfImportReview(props: Props) {
    const draft = props.draftMetadata || props.metadata.metadata;
    const metadataDisabled = props.disabled || props.metadataReadOnly;
    const [authorsText, setAuthorsText] = useState(draft.authors.join('; '));
    const [previewOpen, setPreviewOpen] = useState(false);
    const [preview, setPreview] = useState<string>();
    useEffect(() => {
        const value = draft.authors.join('; ');
        setAuthorsText(previous => parseAuthorInput(previous).join('; ') === value ? previous : value);
    }, [draft.authors]);
    useEffect(() => {
        if (!previewOpen || !props.file || typeof URL.createObjectURL !== 'function')
            return;
        const url = URL.createObjectURL(props.file);
        setPreview(url);
        return () => { URL.revokeObjectURL(url); setPreview(undefined); };
    }, [props.file, previewOpen]);
    return <div className="paper-pdf-review">
    <div className="paper-pdf-review-intro"><span className="paper-pdf-review-mark" aria-hidden="true"><FilePdfOutlined/></span><div><strong>{props.file?.name || 'PDF 文件'}</strong><p>{props.target ? `添加到《${props.target.metadata.title}》` : '核对题名和作者后加入论文库'}</p></div></div>
    {!props.target && props.onMetadataChange && <section className="paper-pdf-metadata-editor" aria-label="修正导入题录">
      <label className="paper-library-import-label">论文题名<Input aria-label="题名" placeholder="输入论文题名" value={draft.title} disabled={metadataDisabled} onChange={(event: { target: { value: string } }) => props.onMetadataChange?.({ ...draft, title: event.target.value, titleSource: 'manual' })}/></label>
      <label className="paper-library-import-label">作者<Input aria-label="作者（分号分隔）" placeholder="用分号分隔多位作者" value={authorsText} disabled={metadataDisabled} onChange={(event: { target: { value: string } }) => { setAuthorsText(event.target.value); props.onMetadataChange?.({ ...draft, authors: parseAuthorInput(event.target.value), authorsSource: 'manual' }); }}/></label>
      {!draft.title.trim() && <Alert type="warning" message="题名为空时将使用文件名"/>}
    </section>}
    {props.metadata.identificationError && <Alert type="warning" showIcon message="题录验证暂未完成，请核对 PDF" description={props.metadata.identificationError}/>}
    {props.conflict ? <Alert type="error" showIcon message="PDF 与当前论文身份不一致" description="请更换文件；若要导入另一篇论文，请从论文库上传。"/> : props.requiresConfirmation && <Alert type="warning" showIcon message="无法自动确认归属，请核对论文与 PDF"/>}
    {props.file && <div className="paper-pdf-preview-section"><button type="button" aria-expanded={previewOpen} onClick={() => setPreviewOpen(open => !open)}>{previewOpen ? <UpOutlined aria-hidden="true"/> : <EyeOutlined aria-hidden="true"/>}<span>{previewOpen ? '收起 PDF 首页' : '查看 PDF 首页'}</span></button>{previewOpen && preview && <iframe className="paper-pdf-preview" src={`${preview}#page=1&toolbar=0`} title="PDF 首页预览"/>}</div>}
    {!props.conflict && props.requiresConfirmation && <Checkbox checked={props.confirmed} disabled={props.disabled} onChange={(event: CheckboxChangeEvent) => props.onConfirmedChange(event.target.checked)}>我已核对，确认将这份 PDF 添加到{props.target ? `《${props.target.metadata.title}》` : '新论文'}</Checkbox>}
  </div>;
}
