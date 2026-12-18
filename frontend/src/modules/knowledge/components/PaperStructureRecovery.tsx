import { Button } from "antd";
import { useTranslation } from "react-i18next";
import { pdfIRDiagnostic, pdfIRQuotaWaiting, type PdfIRController } from "../api/pdfIR";

export function preparingStructure(controller?: PdfIRController) {
  return !!controller && (controller.starting || controller.state.status === "running" ||
    (controller.state.status === "queued" && !pdfIRQuotaWaiting(controller.state)));
}

// Share the viewer's parser and polling lifecycle. A ready response still
// needs the viewer's PDF hash check before it can unlock paper questions.
export default function PaperStructureRecovery({ controller, force = false, disabled = false }: {
  controller: PdfIRController;
  force?: boolean;
  disabled?: boolean;
}) {
  const { i18n } = useTranslation();
  const zh = i18n.language.startsWith("zh");
  const { state, canWrite, start } = controller;
  if (preparingStructure(controller)) return <span role="status">{zh ? "正在解析 PDF…" : "Parsing PDF…"}</span>;
  if (!canWrite) return <span>{zh ? "请联系有编辑权限的用户解析 PDF。" : "Ask a library editor to parse the PDF."}</span>;
  const reparse = force || state.status === "ready" || !!state.document;
  const diagnostic = pdfIRDiagnostic(state.error_message, state.error_code);
  return <>
    {diagnostic && <span>{diagnostic}{" "}</span>}
    {(state.status === "unavailable" || state.error_code === "mineru_auth_failed") &&
      <a href="/settings?section=model_defaults&service=parsing&editor=service&item=mineru">{zh ? "配置 MinerU" : "Configure MinerU"}</a>}
    <Button size="small" disabled={disabled} onClick={() => void start(reparse)}>
      {reparse ? (zh ? "重新解析 PDF" : "Reparse PDF") : (zh ? "解析 PDF" : "Parse PDF")}
    </Button>
  </>;
}
