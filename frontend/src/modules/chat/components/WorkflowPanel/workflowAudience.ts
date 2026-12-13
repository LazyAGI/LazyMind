import { filterWorkflowTabs, workflowStepWasExecuted, type CompositePanelNode, type CompositeLayoutNode, type WorkflowUI, type WorkflowSession, type WorkflowRuntimeProjection } from '../../store/workflowPanel';

/** Chat and Task Center must apply the same audience and runtime visibility rules. */
export function workflowTabsForAudience(ui: WorkflowUI, session: Pick<WorkflowSession, 'slots' | 'steps' | 'projection'> & Partial<Pick<WorkflowSession, 'workflow_mode'>>, developer: boolean) {
  const visibleUI = workflowUIForAudience(ui, developer, session.projection);
  return filterWorkflowTabs(visibleUI.tabs, session.slots, visibleUI.tab_visibility_ready_material, session,
    visibleUI.hide_skipped_steps ?? true, visibleUI.hide_unstarted_steps);
}

export function hiddenUserSlots(ui: WorkflowUI): Set<string> {
  return new Set([
    ...(ui.slotDefinitions ?? []),
    ...(ui.tabs ?? []).flatMap(tab => tab.slots),
  ].filter(slot => slot.user_visible === false).map(slot => slot.id));
}

/** Prune both current layout trees and legacy nested columns/tabs. */
function pruneLayout(value: unknown, hidden: Set<string>): unknown {
  if (typeof value === 'string') return hidden.has(value) ? undefined : value;
  if (Array.isArray(value)) {
    const children = value.map(child => pruneLayout(child, hidden)).filter(child => child !== undefined);
    return children.length ? children : undefined;
  }
  if (!value || typeof value !== 'object') return value;
  const result = { ...value } as Record<string, unknown>;
  for (const key of ['slot', 'tabs', 'children']) {
    if (!(key in result)) continue;
    const child = pruneLayout(result[key], hidden);
    if (child === undefined) return undefined;
    result[key] = child;
  }
  return result;
}

export function workflowUIForAudience(ui: WorkflowUI, developer: boolean, projection?: WorkflowRuntimeProjection): WorkflowUI {
  const hidden = hiddenUserSlots(ui);
  if (developer || !hidden.size) return ui;
  return {
    ...ui,
    // Strip private content without erasing stages which have actually executed.
    tabs: ui.tabs?.map(tab => ({
      ...tab,
      slots: tab.slots.filter(slot => !hidden.has(slot.id)),
      composite_layout: pruneLayout(tab.composite_layout, hidden) as CompositePanelNode | CompositeLayoutNode[] | undefined,
      generation_process: tab.generation_process && !hidden.has(tab.generation_process.result_slot)
        ? { ...tab.generation_process, slots: tab.generation_process.slots.filter(slot => !hidden.has(slot)) }
        : undefined,
    })).filter(tab => tab.slots.length > 0 || (tab.status_step_ids?.length ? tab.status_step_ids : [tab.step_id || tab.id])
      .some(id => workflowStepWasExecuted(projection, id))),
  };
}
