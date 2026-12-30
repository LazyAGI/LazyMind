import { useEffect, useRef, useState } from 'react';
import { message } from 'antd';
import { useTranslation } from 'react-i18next';
import JSZip from '@progress/jszip-esm';
import { addWorkflowLogTimeline } from './workflowLogTimeline';
import { AgentAppsAuth } from '@/components/auth';
import { assistantBridgeJSON, AssistantBridgeRequestError } from '@/runtime/assistantSession';
import { downloadWorkflowFile, getWorkflowDownloadHost, readEmbeddedWorkflowHostLogs, WorkflowDownloadCancelled } from '@/modules/chat/utils/workflowDownload';
import { WorkflowSessionApi, type LogRecord } from '@/modules/chat/utils/request';
import { encodeWorkflowLogSource, maxWorkflowLogArchiveBytes, unavailableWorkflowLogSource, type WorkflowLogSourceReport } from './workflowLogManifest';

interface ExternalRuntimeTurn {
  turn_id: string;
  client_version?: string;
  model?: string;
  model_provider?: string;
  reasoning_effort?: string;
}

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

  async function exportLogs(includeConversation = false) {
    if (pending.current) return;
    const identity = AgentAppsAuth.getSessionIdentity();
    const request = new AbortController();
    const cutoff = Date.now();
    pending.current = request;
    setBusy(true);
    const current = () => !request.signal.aborted && identity === AgentAppsAuth.getSessionIdentity();
    const missing: string[] = [];
    try {
      const response = await WorkflowSessionApi().getRunLogs(runId, cutoff, { signal: request.signal }, includeConversation);
      const data = response.data.result;
      if (!data || data.run_id !== runId) throw new Error('Invalid workflow log response');
      if (!current()) return;
      const zip = new JSZip();
      const sources: WorkflowLogSourceReport[] = [];
      function addReport(report: WorkflowLogSourceReport) {
        sources.push(report);
        if (report.truncated) {
          const key = report.reason === 'field_limit' ? 'chat.workflowLogsFieldsClipped' : 'chat.workflowLogsTruncated';
          missing.push(t(key, { file: report.file }));
        }
      }
      let runtimeTurns: ExternalRuntimeTurn[] = [];
      const attemptStages = new Map<string, string>();
      for (const row of data.scheduling as (LogRecord & { attempt_id?: string; step_id?: string })[]) {
        if (row.attempt_id && row.step_id) attemptStages.set(row.attempt_id, row.step_id);
      }
      function add(name: string, rows: LogRecord[], failure?: string, omitted = 0, untimedSteering = 0) {
        const { content, report } = encodeWorkflowLogSource(name, rows, row =>
          attemptStages.get((row as { attempt_id?: string }).attempt_id ?? ''));
        if (failure === 'no_bound_history') {
          report.reason = failure;
        } else if (failure) {
          report.status = content ? 'partial' : 'unavailable';
          report.available_record_count = null;
          report.reason = failure;
        }
        if (omitted) {
          report.truncated = true;
          report.reason = 'host_byte_limit';
          report.available_record_count = rows.length + omitted;
          report.host_omitted_record_count = omitted;
        }
        if (untimedSteering) {
          report.status = content ? 'partial' : 'unavailable';
          report.reason ??= 'steering_timestamp_unavailable';
          report.available_record_count = null;
          report.untimed_steering_record_count = untimedSteering;
          missing.push(t('chat.workflowLogsUntimedSteering'));
        }
        addReport(report);
        if (content) zip.file(name, content);
        return Boolean(rows.length);
      }
      if (!add('lazymind.jsonl', data.scheduling, data.unavailable) || data.unavailable) {
        missing.push(t('chat.workflowLogsNoScheduling'));
      }
      if (includeConversation) {
        const reason = data.conversation_status === 'exported' ? undefined : data.conversation_status ?? 'conversation_unsupported';
        add('lazymind-conversation.jsonl', data.conversation ?? [], reason);
      }
      if (data.host_required) {
        const providers: Record<string, string> = { codex: 'Codex', workbuddy: 'WorkBuddy', 'deepseek-harness': 'DSH' };
        const host = providers[data.host_provider ?? ''] || t('chat.workflowLogsExternalAgent');
        if (data.host_grant) {
          try {
            type HostLogs = {
              run_id: string;
              entries: (LogRecord & { omitted_count?: number })[];
              runtime_turns?: ExternalRuntimeTurn[];
            };
            const result = await (readEmbeddedWorkflowHostLogs<HostLogs>(data.host_grant, request.signal) ?? assistantBridgeJSON<HostLogs>(
              `/workflow-runs/${encodeURIComponent(runId)}/host-logs`, {
                method: 'POST', headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ grant: data.host_grant }), signal: request.signal,
                credentials: 'omit', redirect: 'error', cache: 'no-store',
              }, 17000));
            if (result.run_id !== runId || !Array.isArray(result.entries)) throw new Error('Invalid host log response');
            runtimeTurns = result.runtime_turns ?? [];
            const omitted = (event: string) => {
              const count = result.entries.find(row => row.event === event)?.omitted_count ?? 0;
              return Number.isSafeInteger(count) && count > 0 ? count : 0;
            };
            const isDialogue = (row: LogRecord) => row.event === 'conversation.user' || row.event === 'conversation.assistant';
            const operational = result.entries.filter(row => !isDialogue(row) && !row.event.endsWith('.truncated') && row.event !== 'conversation.untimed');
            if (!add('external-agent.jsonl', operational, undefined, omitted('export.truncated'))) {
              missing.push(t('chat.workflowLogsHostEmpty', { host }));
            }
            if (includeConversation) {
              const dialogue = result.entries.filter(isDialogue);
              const untimed = omitted('conversation.untimed');
              const dropped = omitted('conversation.truncated');
              let reason = data.host_provider === 'codex' ? undefined : 'conversation_unsupported';
              if (!reason && dialogue.length && !untimed && !dropped && !dialogue.some(row => row.event === 'conversation.user')) {
                reason = 'user_input_unavailable';
                missing.push(t('chat.workflowLogsMissingInput'));
              }
              add('external-conversation.jsonl', dialogue, reason, dropped, untimed);
            }
          } catch (error) {
            const code = error instanceof AssistantBridgeRequestError ? error.code : undefined;
            const reason = code === 'LOG_HOST_NOT_PAIRED' || code === 'LOG_HOST_TIMEOUT'
              || code === 'LOG_HOST_BUSY' || code === 'LOG_HOST_INVALID_RESULT'
              ? code.toLowerCase() : 'log_host_unavailable';
            sources.push(unavailableWorkflowLogSource('external-agent.jsonl', reason));
            if (includeConversation) sources.push(unavailableWorkflowLogSource('external-conversation.jsonl', reason));
            const key = code === 'LOG_HOST_NOT_PAIRED'
              ? 'chat.workflowLogsHostUnpaired' : 'chat.workflowLogsHostUnavailable';
            missing.push(t(key, { host }));
          }
        } else {
          sources.push(unavailableWorkflowLogSource('external-agent.jsonl', 'log_host_not_paired'));
          if (includeConversation) sources.push(unavailableWorkflowLogSource('external-conversation.jsonl', 'log_host_not_paired'));
          missing.push(t('chat.workflowLogsHostUnpaired', { host }));
        }
      } else if (!add('native-agent.jsonl', data.agent, data.agent_unavailable ?? data.unavailable)
        || data.agent_unavailable || data.unavailable) {
        missing.push(t('chat.workflowLogsNoNativeAgent'));
      }
      if (includeConversation && !zip.file('lazymind-conversation.jsonl') && !zip.file('external-conversation.jsonl')) {
        missing.push(t('chat.workflowLogsNoConversation'));
      }
      if ((data.diagnostics || data.host_provider)
        && (Object.keys(zip.files).length || sources.some(source => source.status === 'unavailable'))) {
        zip.file('diagnostics.json', JSON.stringify({
          schema_version: 1,
          run_id: runId,
          snapshot_kind: 'persisted_run_metadata',
          workflow: data.diagnostics,
          ...(data.host_provider ? {
            external_runtime: {
              provider: data.host_provider,
              ...(runtimeTurns.length ? { source: 'codex_rollout', turns: runtimeTurns } : {}),
              missing_fields: [
                ...(!runtimeTurns.length || runtimeTurns.some(turn => !turn.client_version) ? ['client_version'] : []),
                ...(!runtimeTurns.length || runtimeTurns.some(turn => !turn.model) ? ['model'] : []),
                ...(!runtimeTurns.length || runtimeTurns.some(turn => !turn.model_provider) ? ['model_provider'] : []),
                ...(!runtimeTurns.length || runtimeTurns.some(turn => !turn.reasoning_effort) ? ['reasoning_effort'] : []),
              ],
            },
          } : {}),
        }, null, 2) + '\n');
      }
      if (!current()) return;
      if (Object.keys(zip.files).length === 0 && !sources.some(source => source.status === 'unavailable' || source.truncated)) {
        message.warning(missing.join(' · '));
        return;
      }
      if (data.correlation_version === 1 && Object.keys(zip.files).some(name => name.endsWith('.jsonl'))) {
        addReport(await addWorkflowLogTimeline(zip, data));
      }
      zip.file('summary.txt', `Workflow run ID: ${runId}\nExport cutoff (UTC): ${data.cutoff}\n`);
      zip.file('manifest.json', JSON.stringify({
        schema_version: 1, run_id: runId, cutoff: data.cutoff,
        ...(includeConversation ? { include_conversation: true } : {}), sources,
      }, null, 2) + '\n');
      const blob = await zip.generateAsync({ type: 'blob', compression: 'DEFLATE' });
      if (!current()) return;
      if (blob.size > maxWorkflowLogArchiveBytes) {
        message.error(t('chat.workflowLogsTooLarge', {
          size: blob.size.toLocaleString(), limit: maxWorkflowLogArchiveBytes.toLocaleString(),
        }));
        return;
      }
      const saveInHost = getWorkflowDownloadHost() !== null;
      await downloadWorkflowFile({ blob, filename: `workflow-logs-${runId}.zip` });
      if (!current()) return;
      if (missing.length) message.warning(t('chat.workflowLogsPartial', { reason: missing.join(' · ') }));
      else message.success(t(saveInHost ? 'chat.workflowLogsSaved' : 'chat.workflowLogsDownloadStarted'));
    } catch (error) {
      if (!current()) return;
      if (error instanceof WorkflowDownloadCancelled) message.info(t('chat.workflowLogsSaveCanceled'));
      else message.error(t('chat.workflowLogsExportFailed'));
    } finally {
      if (pending.current === request) pending.current = undefined;
      if (!request.signal.aborted) setBusy(false);
    }
  }

  return { busy, exportLogs };
}
