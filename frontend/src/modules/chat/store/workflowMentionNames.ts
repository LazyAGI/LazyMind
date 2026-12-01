import { create } from 'zustand';

const localizedRefs = new Set(['builtin:ppt-workflow', 'builtin:image-workflow-v2', 'builtin:writer-workflow']);
type WorkflowNames = ReadonlyMap<string, string>;
const emptyNames: WorkflowNames = new Map();
const useNamesByLocale = create<Record<string, WorkflowNames>>(() => ({}));

// Share the composer's catalog with history. Only public built-in names may cross conversations.
export function rememberWorkflowMentionNames(locale: string, workflows: Array<Record<string, unknown>>) {
  const names = new Map<string, string>();
  for (const item of workflows) {
    if (typeof item.workflow_ref === 'string' && localizedRefs.has(item.workflow_ref) && typeof item.name === 'string' && item.name) {
      names.set(item.workflow_ref, item.name);
    }
  }
  useNamesByLocale.setState({ [locale]: names });
}

export function useWorkflowMentionNames(locale: string) {
  return useNamesByLocale(state => state[locale] ?? emptyNames);
}

export function workflowMentionLabel(names: WorkflowNames, ref: string, savedName: string) {
  const name = names.get(ref);
  if (!name) return savedName;
  // Duplicate catalog names include the workflow ID or full ref in parentheses.
  const suffix = [ref, ref.slice('builtin:'.length)].map(id => `（${id}）`).find(value => savedName.endsWith(value));
  return name + (suffix || '');
}
