import { useRef, useState } from "react";
import { Button } from "antd";
import { v4 as uuid } from "uuid";
import { acquireLibraryPDF } from "../api/academicReferences";
import { needsAccessCheck } from "./libraryAccess";
export interface AcquisitionScope { dataset: string; isCurrentScope: () => boolean; onAccessFailure: () => void }
import type { ImportOperation } from "../api/academicReferences";

interface Props {
    scope: AcquisitionScope;
    paperId: string;
    revision: number;
    disabled: boolean;
    operations: ImportOperation[];
    refresh: () => void;
}

// Parent keys the component by dataset, paper and revision. A lost response
// reuses the same key. A terminal job permits an intentional new request.
export default function AcquirePaperPdf({ scope, paperId, revision, disabled, operations, refresh }: Props) {
    const [batch, setBatch] = useState<string>();
    const [busy, setBusy] = useState(false);
    const [detached, setDetached] = useState(false);
    const [error, setError] = useState("");
    const key = useRef("");
    const pending = useRef(false);
    const job = batch && operations.find(op => op.id === batch && op.target_dataset_id === scope.dataset);
    const terminal = !!job && ["failed", "partial_failed", "canceled", "succeeded", "skipped"].includes(job.status);
    const waiting = !!batch && !terminal;
    async function submit() {
        if (pending.current || disabled || detached || waiting || !scope.isCurrentScope()) return;
        pending.current = true;
        setBusy(true);
        setError("");
        key.current ||= uuid();
        try {
            const receipt = await acquireLibraryPDF(scope.dataset, paperId, revision, key.current);
            if (!scope.isCurrentScope()) return;
            key.current = "";
            setBatch(receipt.batch_id);
            refresh();
        } catch (cause) {
            if (!scope.isCurrentScope()) return;
            if (needsAccessCheck(cause)) { scope.onAccessFailure(); return; }
            const response = (cause as {response?: {status?: number; data?: {code?:string; error?:{code?:string}}}})?.response;
            const code = response?.data?.error?.code || response?.data?.code;
            if (code === "PDF_REASSOCIATION_REQUIRED") {
                setDetached(true);
                setError("原件已解除关联，请使用“添加 PDF”手动重新关联。");
                return;
            }
            const active = code === "PDF_ACQUISITION_ACTIVE";
            setError(active ? "已有查找任务，请在通知中查看进度。" : response?.status === 409 ?
                "题录或附件已变化，请刷新后核对。" : "未能确认任务是否提交。可重试，重复提交不会创建新任务。");
            if (response?.status === 409) refresh();
        } finally {
            pending.current = false;
            setBusy(false);
        }
    }
    const label = waiting ? "已提交查找" : terminal ? "重新查找 PDF" : "查找并下载 PDF";
    return <div className="paper-acquire-pdf">
        <Button size="small" aria-label={label} aria-busy={busy} loading={busy} disabled={disabled || detached || waiting} onClick={() => void submit()}>
            {label}
        </Button>
        <span role={error ? "alert" : "status"}>{error || (waiting ? "可在通知中查看进度。" :
            terminal ? "本次处理已结束，请在通知中核对结果。" : "使用题录检索全文，并补充缺失的文献信息。")}</span>
    </div>;
}
