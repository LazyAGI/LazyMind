import { useEffect, useRef, useState } from 'react';
import { message } from 'antd';
import { useTranslation } from 'react-i18next';
import JSZip from '@progress/jszip-esm';
import { addWorkflowLogTimeline } from './workflowLogTimeline';
import { AgentAppsAuth } from '@/components/auth';
import { assistantBridgeJSON, AssistantBridgeRequestError } from '@/runtime/assistantSession';
import { downloadWorkflowFile, readEmbeddedWorkflowHostLogs, WorkflowDownloadCancelled } from '@/modules/chat/utils/workflowDownload';
import { WorkflowSessionApi, type LogRecord } from '@/modules/chat/utils/request';
import { encodeWorkflowLogSource, unavailableWorkflowLogSource, type WorkflowLogSourceReport } from './workflowLogManifest';

export function useWorkflowLogExport(runId: string) {
  const { t } = useTranslation();
  const [busy, setBusy] = useState(false);
  const pending = useRef<AbortController>();
  useEffect(() => {
    setBusy(false);
    return () => {
      pending.current?.abort();
      pending.current = undefined;
    };
  }, [runId]);

  async function exportLogs() {
    if (pending.current) return;
    const identity = AgentAppsAuth.getSessionIdentity();
    const request = new AbortController();
    const cutoff = Date.now();
    pending.current = request;
    setBusy(true);
    const current = () => !request.signal.aborted && identity === AgentAppsAuth.getSessionIdentity();
    const missing: string[] = [];
    try {
      const response = await WorkflowSessionApi().getRunLogs(runId, cutoff, { signal: request.signal });
      const data = response.data.result;
      if (!data || data.run_id !== runId) throw new Error('Invalid workflow log response');
      if (!current()) return;
      const zip = new JSZip();
      const sources: WorkflowLogSourceReport[] = [];
      function add(name: string, rows: LogRecord[]) {
        const { content, report } = encodeWorkflowLogSource(name, rows);
        sources.push(report);
        if (report.truncated) missing.push(t('chat.workflowLogsTruncated', { file: name }));
        if (content) zip.file(name, content);
        return Boolean(rows.length);
      }
      if (!add('lazymind.jsonl', data.scheduling)) missing.push(t('chat.workflowLogsNoScheduling'));
      if (data.host_required) {
        const providers: Record<string, string> = { codex: 'Codex', workbuddy: 'WorkBuddy', 'deepseek-harness': 'DSH' };
        const host = providers[data.host_provider ?? ''] || t('chat.workflowLogsExternalAgent');
        if (data.host_grant) {
          try {
            type HostLogs = { run_id: string; entries: LogRecord[] };
            const result = await (readEmbeddedWorkflowHostLogs<HostLogs>(data.host_grant, request.signal) ?? assistantBridgeJSON<HostLogs>(
              `/workflow-runs/${encodeURIComponent(runId)}/host-logs`, {
                method: 'POST', headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ grant: data.host_grant }), signal: request.signal,
                credentials: 'omit', redirect: 'error', cache: 'no-store',
              }, 17000));
            if (result.run_id !== runId || !Array.isArray(result.entries)) throw new Error('Invalid host log response');
            if (!add('external-agent.jsonl', result.entries)) missing.push(t('chat.workflowLogsHostEmpty', { host }));
          } catch (error) {
            const code = error instanceof AssistantBridgeRequestError ? error.code : undefined;
            const reason = code === 'LOG_HOST_NOT_PAIRED' || code === 'LOG_HOST_TIMEOUT'
              || code === 'LOG_HOST_BUSY' || code === 'LOG_HOST_INVALID_RESULT'
              ? code.toLowerCase() : 'log_host_unavailable';
            sources.push(unavailableWorkflowLogSource('external-agent.jsonl', reason));
            const key = code === 'LOG_HOST_NOT_PAIRED'
              ? 'chat.workflowLogsHostUnpaired' : 'chat.workflowLogsHostUnavailable';
            missing.push(t(key, { host }));
          }
        } else {
          sources.push(unavailableWorkflowLogSource('external-agent.jsonl', 'log_host_not_paired'));
          missing.push(t('chat.workflowLogsHostUnpaired', { host }));
        }
      } else if (!add('native-agent.jsonl', data.agent)) {
        missing.push(t('chat.workflowLogsNoNativeAgent'));
      }
      if (data.diagnostics && Object.keys(zip.files).length) {
        zip.file('diagnostics.json', JSON.stringify({
          schema_version: 1,
          run_id: runId,
          snapshot_kind: 'persisted_run_metadata',
          workflow: data.diagnostics,
        }, null, 2) + '\n');
      }
      if (!current()) return;
      if (Object.keys(zip.files).length === 0) {
        message.warning(missing.join(' · '));
        return;
      }
      if (data.correlation_version === 1) await addWorkflowLogTimeline(zip, data);
      zip.file('summary.txt', `Workflow run ID: ${runId}\nExport cutoff (UTC): ${data.cutoff}\n`);
      zip.file('manifest.json', JSON.stringify({ schema_version: 1, run_id: runId, cutoff: data.cutoff, sources }, null, 2) + '\n');
      const blob = await zip.generateAsync({ type: 'blob', compression: 'DEFLATE' });
      if (!current()) return;
      await downloadWorkflowFile({ blob, filename: `workflow-logs-${runId}.zip` });
      if (missing.length && current()) message.warning(t('chat.workflowLogsPartial', { reason: missing.join(' · ') }));
    } catch (error) {
      if (!(error instanceof WorkflowDownloadCancelled) && current()) message.error(t('chat.workflowLogsExportFailed'));
    } finally {
      if (pending.current === request) pending.current = undefined;
      if (!request.signal.aborted) setBusy(false);
    }
  }

  return { busy, exportLogs };
}
