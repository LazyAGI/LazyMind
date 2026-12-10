import { useMemo, useState, type ReactNode } from 'react';
import { structuredPatch } from 'diff';
import { useTranslation } from 'react-i18next';
import type { AdaptiveVersionContent } from '../../workflowAdaptiveApi';

export function buildFileDiff(path: string, before: string, after: string) {
  const patch = structuredPatch(path, path, before, after, '', '', { context: 3, timeout: 100 });
  if (!patch) return undefined;
  let added = 0; let removed = 0;
  const lines = patch.hunks.flatMap(hunk => {
    let oldLine = hunk.oldStart; let newLine = hunk.newStart;
    return [{ text: `@@ -${hunk.oldStart},${hunk.oldLines} +${hunk.newStart},${hunk.newLines} @@`, kind: 'hunk', oldLine: '', newLine: '' },
      ...hunk.lines.map(text => {
        const kind = text.startsWith('+') ? 'added' : text.startsWith('-') ? 'removed' : text.startsWith('\\') ? 'meta' : 'context';
        if (kind === 'added') added++;
        if (kind === 'removed') removed++;
        return { text, kind, oldLine: kind === 'added' || kind === 'meta' ? '' : String(oldLine++), newLine: kind === 'removed' || kind === 'meta' ? '' : String(newLine++) };
      })];
  });
  return { lines, added, removed };
}
function FileDiff({ path, before, after }: { path: string; before: string; after: string }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const diff = useMemo(() => open ? buildFileDiff(path, before, after) : undefined, [open, path, before, after]);
  const title = path === 'scenario/state.yml' ? 'steps' : path === 'workflow.yaml' ? 'definition' : path === 'scenario/scenario.md' ? 'scenario' : path === 'scenario/layout.json' ? 'layout' : path.startsWith('scripts/') ? 'script' : 'file';
  return <details className='version-report__file' onToggle={event => setOpen(event.currentTarget.open)}>
    <summary><span>{t(`chat.versionReportFile_${title}`)}</span><code>{path}</code>{diff && <span className='version-report__counts'><b>+{diff.added}</b> <i>−{diff.removed}</i></span>}</summary>
    {open && (diff ? <><div className='version-report__diff' role='region' aria-label={`${t('chat.versionReportDiff')}: ${path}`} tabIndex={0}>
      <table><thead><tr><th>{t('chat.versionReportBefore')}</th><th>{t('chat.versionReportAfter')}</th><th>{t('chat.versionReportCode')}</th></tr></thead>
        <tbody>{diff.lines.slice(0, 2000).map((line, i) => <tr key={i} className={`version-report__line--${line.kind}`}>
          <td>{line.oldLine}</td><td>{line.newLine}</td><td><code>{line.text}</code></td>
        </tr>)}</tbody></table>
    </div>{diff.lines.length > 2000 && <p>{t('chat.versionReportTruncated')}</p>}</> : <p role='status'>{t('chat.versionReportDiffTimeout')}</p>)}
  </details>;
}
const knownFields = new Set(['prompt', 'label', 'inputs', 'outputs', 'tools', 'terminal_tools', 'acceptance_criteria', 'mode', 'route', 'rerun_when']);
export default function VersionChangeReport({ record, summaryEditor }: { record: AdaptiveVersionContent; summaryEditor: ReactNode }) {
  const { t } = useTranslation();
  const base = record.baselineFiles;
  const paths = base ? [...new Set([...Object.keys(base), ...Object.keys(record.files)])].filter(path => base[path] !== record.files[path]).sort() : [];
  const gaps = record.adjustmentFeedback?.gaps || [];
  const changes = record.baselineChanges || [];
  return <div className='version-report'>
    <p className='version-report__scope'>{record.baselineVersion} → {record.displayVersion} · {t('chat.versionReportScope')}</p>
    <section><h3>{t('chat.versionReportOverview')}</h3>{summaryEditor}</section>
    {!!record.reuseDecisions?.length && <section><h3>{t('chat.workflowSelectiveReplay')}</h3>
      <ul>{record.reuseDecisions.map(decision => <li key={decision.stepId}>
        <strong>{decision.stepId} · {t(decision.reuse ? 'chat.workflowResultReused' : 'chat.workflowResultRerun')}</strong>
        <p>{decision.reason}</p>
      </li>)}</ul>
    </section>}
    <section><h3>{t('chat.versionReportReasons')}</h3>
      {gaps.length ? gaps.map(gap => {
        const requirement = record.adjustmentFeedback?.requirements?.find(item => item.id === gap.requirementId);
        return <article key={gap.id} className='version-report__reason'>
          {requirement && <p><strong>{t('chat.versionReportRequirement')}</strong>{requirement.quote || requirement.meaning}</p>}
          <p><strong>{t('chat.versionReportEvidence')}</strong>{gap.evidence}</p>
          <p><strong>{t('chat.versionReportExpected')}</strong>{gap.expectedImprovement}</p>
          <small>{t('chat.versionReportAffectedStep')} {gap.stepId}</small>
        </article>;
      }) : <p>{t('chat.versionReportNoReason')}</p>}
    </section>
    <section><h3>{t('chat.versionReportSteps')}</h3>
      {changes.length ? <ul>{changes.map((change, index) => <li key={`${change.kind}:${change.target}:${index}`}>
        <strong>{t(`chat.workflowBaselineChange_${change.kind}`)}{change.target && `：${change.target}`}</strong>
        {!!change.fields?.length && <p>{t('chat.versionReportChangedFields')}{change.fields.map(field => knownFields.has(field) ? t(`chat.versionReportField_${field}`) : field).join(' / ')}</p>}
      </li>)}</ul> : <p>{t('chat.workflowNoBaselineChanges')}</p>}
      {!!record.changes.length && <details><summary>{t('chat.versionReportOperations')}</summary><ul>{record.changes.map((op, i) => <li key={i}>
        <strong>{t(`chat.versionReportOperation_${op.kind}`)} · {op.stepLabel || op.stepId}</strong><p>{op.description}</p>
      </li>)}</ul></details>}
    </section>
    <section><h3>{t('chat.versionReportFiles')} <small>{paths.length}</small></h3><p>{t('chat.versionReportLegend')}</p>
      {paths.map(path => <FileDiff key={path} path={path} before={base![path] || ''} after={record.files[path] || ''} />)}
      {!base && <p>{t('chat.versionReportMissingBaseline')}</p>}
    </section>
    <section><h3>{t('chat.versionReportValidation')}</h3>
      {record.hasUnvalidatedEdits && <p className='version-report__warning'>{t('chat.workflowVersionEdited')}</p>}
      <details className='version-report__comparison'>
        <summary>{t('chat.versionReportComparisonEvidence')}</summary>
        <div className='version-report__comparison-text' role='textbox' aria-readonly='true' aria-multiline='true' aria-label={t('chat.versionReportComparisonEvidence')} tabIndex={0}>
          {record.comparison?.reason || t('chat.versionReportNotCompared')}
        </div>
      </details>
    </section>
  </div>;
}
