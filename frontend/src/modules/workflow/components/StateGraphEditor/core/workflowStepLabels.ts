import type { GraphModel, StepNode } from './model';
import type { WorkflowModel, WorkflowUiTab } from './workflowModel';

function ownsTabTitle(tab: WorkflowUiTab) {
  return tab.label_source === 'tab' || tab.slot_scope === 'selected' || (tab.status_step_ids?.length ?? 0) > 1;
}

// Only a dedicated step tab edits its producer. Review pages without outputs,
// independent pages and unbound legacy result pages have their own titles.
export function stepForTab(tab: WorkflowUiTab, nodes: ReadonlyMap<string, StepNode>) {
  if (ownsTabTitle(tab)) return undefined;
  const node = nodes.get(tab.step_id || tab.id);
  return node?.outputs.length ? node : undefined;
}

export function withStepTabLabels(model: WorkflowModel, graph: GraphModel, mode: 'display' | 'snapshot' = 'display'): WorkflowModel {
  if (!model.ui) return model;
  const nodes = new Map(graph.nodes.map(node => [node.id, node]));
  const tabs = model.ui.tabs.map(tab => {
    const node = stepForTab(tab, nodes);
    if (!node) return tab;
    // Keep translated aliases in the authored snapshot for lossless undo.
    // The display always follows the graph, even before the first edit.
    if (mode === 'snapshot' && node.id !== tab.id && node.label !== node.id && Object.values(model.i18n ?? {}).some(locale =>
      (locale as { tabs?: Record<string, { label?: string }> } | null)?.tabs?.[tab.id]?.label,
    )) return tab;
    const label = node.label || node.id;
    return tab.label === label ? tab : { ...tab, label };
  });
  return { ...model, ui: { ...model.ui, tabs } };
}

function withoutTranslatedLabels(value: unknown, ids: ReadonlySet<string>): unknown {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return value;
  return Object.fromEntries(Object.entries(value).map(([id, entry]) => {
    if (!ids.has(id) || !entry || typeof entry !== 'object' || Array.isArray(entry)) return [id, entry];
    const translated = { ...entry } as Record<string, unknown>;
    delete translated.label;
    return [id, translated];
  }));
}

/** Apply an authored step rename to its presentation in the same save. */
export function syncWorkflowStepLabels(model: WorkflowModel, previous: GraphModel, next: GraphModel): WorkflowModel {
  const previousNodes = new Map(previous.nodes.map(node => [node.id, node]));
  const renamed = new Map(next.nodes.filter(node => {
    const old = previousNodes.get(node.id);
    return old ? old.label !== node.label || (!old.outputs.length && node.outputs.length > 0) : node.outputs.length > 0;
  }).map(node => [node.id, node.label || node.id]));
  const steps = next.nodes.map(node => ({ id: node.id, label: node.label }));
  if (!renamed.size) return { ...model, steps };

  const renamedTabs = new Set<string>();
  const tabs = model.ui?.tabs.map(tab => {
    if (ownsTabTitle(tab)) return tab;
    let stepId = tab.step_id || (next.nodes.some(node => node.id === tab.id) ? tab.id : undefined);
    // Unbound result pages are associated by their exact output set at publish.
    // Sync only a unique producer so a shared results page is not mislabelled.
    if (!stepId && tab.slots.length) {
      const slots = new Set(tab.slots.map(slot => slot.id));
      // An edit can add a producer, but cannot safely transfer ownership
      // between steps or disambiguate a formerly shared page.
      const producers = new Set([...previous.nodes, ...next.nodes].filter(node => {
        const outputs = new Set(node.outputs.map(output => output.material));
        return outputs.size === slots.size && [...outputs].every(id => slots.has(id));
      }).map(node => node.id));
      if (producers.size === 1) stepId = [...producers][0];
    }
    if (!stepId || !renamed.has(stepId)) return tab;
    renamedTabs.add(tab.id);
    // Publishing normalizes a bound tab's ID to its step ID.
    renamedTabs.add(stepId);
    return { ...tab, label: renamed.get(stepId)! };
  });

  const renamedSteps = new Set(renamed.keys());
  const i18n = model.i18n && Object.fromEntries(Object.entries(model.i18n).map(([language, value]) => {
    if (!value || typeof value !== 'object' || Array.isArray(value)) return [language, value];
    const locale = { ...value } as Record<string, unknown>;
    // The custom name is language-independent. Old translations must not
    // replace it when the published catalog applies the UI locale.
    if (locale.steps) locale.steps = withoutTranslatedLabels(locale.steps, renamedSteps);
    if (locale.tabs) locale.tabs = withoutTranslatedLabels(locale.tabs, renamedTabs);
    return [language, locale];
  }));

  return {
    ...model,
    steps,
    ...(model.ui && tabs ? { ui: { ...model.ui, tabs } } : {}),
    ...(i18n ? { i18n } : {}),
  };
}
