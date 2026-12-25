import jsYaml from 'js-yaml';
import { collectCompositeSlotIds, type WorkflowModel } from './workflowModel';
import type { GraphModel } from './model';

/**
 * Serialize a WorkflowModel back to a canonical workflow.yaml YAML string.
 * Slots are sourced from GraphModel.slots (single source of truth) rather than
 * WorkflowModel.slots (which is no longer maintained).
 * i18n block is preserved as-is.
 */
export function serializeWorkflowModel(model: WorkflowModel, graphModel?: GraphModel): string {
  const doc: Record<string, unknown> = {};

  doc.id = model.id;
  doc.name = model.name;
  if (model.description) doc.description = model.description;
  if (model.when_to_use) doc.when_to_use = model.when_to_use;
  if (model.runtime) doc.runtime = model.runtime;
  if (model.artifact_actions) doc.artifact_actions = model.artifact_actions;

  if (model.tool_scripts && model.tool_scripts.length > 0) {
    doc.tool_scripts = model.tool_scripts.map((ts) => ({
      path: ts.path,
      functions: ts.functions,
    }));
  }

  // GraphModel owns membership and labels, not declaration order. A state.yml
  // dictionary's iteration order must not replace the user's workflow declaration.
  // Keep surviving declarations in place, then append new/renamed nodes.
  const nodesById = new Map(graphModel?.nodes.map((node) => [node.id, node]));
  const declaredIds = new Set(model.steps.map((step) => step.id));
  const stepsSource = graphModel ? [
    ...model.steps.flatMap((step) => {
      const node = nodesById.get(step.id);
      return node ? [{ id: node.id, label: node.label }] : [];
    }),
    ...graphModel.nodes.filter((node) => !declaredIds.has(node.id)).map((node) => ({ id: node.id, label: node.label })),
  ] : model.steps;
  if (stepsSource.length > 0) {
    doc.steps = stepsSource.map((s) => ({ id: s.id, label: s.label }));
  }

  // Slots come from GraphModel.slots when available; fall back to WorkflowModel.slots for
  // backward-compatibility (e.g. when called without a graphModel).
  const slotsSource = graphModel
    ? Object.values(graphModel.slots)
    : model.slots;

  if (slotsSource.length > 0) {
    doc.slots = slotsSource.map((slot) => {
      const entry: Record<string, unknown> = { id: slot.id, type: slot.type };
      if (slot.label) entry.label = slot.label;
      if (slot.cardinality === 'list') {
        entry.cardinality = 'list';
        if (slot.ordered) entry.ordered = true;
        if (slot.allow_manual_add !== undefined) entry.allow_manual_add = slot.allow_manual_add;
      }
      if (slot.summary_max_chars != null) entry.summary_max_chars = slot.summary_max_chars;
      if (slot.external) entry.external = true;
      return entry;
    });
  }

  if (model.ui?.tabs && model.ui.tabs.length > 0) {
    const uiDoc: Record<string, unknown> = {};

    // Serialize global ui.slots
    if (model.ui.slots && Object.keys(model.ui.slots).length > 0) {
      uiDoc.slots = model.ui.slots;
    }

    uiDoc.tabs = model.ui.tabs.map((tab) => {
      const t: Record<string, unknown> = { id: tab.id };
      if (tab.step_id) t.step_id = tab.step_id;
      if (tab.status_step_ids?.length) t.status_step_ids = tab.status_step_ids;
      if (tab.label_source) t.label_source = tab.label_source;
      if (tab.slot_scope) t.slot_scope = tab.slot_scope;
      // The editor falls back to the node ID even if no rename event ran.
      // Preserve separately authored pages, including shared result tabs.
      const node = nodesById.get(tab.step_id ?? tab.id);
      const fallback = node && node.label === node.id && node.outputs.length > 0 &&
        tab.label_source !== 'tab' && tab.slot_scope !== 'selected' && (tab.status_step_ids?.length ?? 0) <= 1;
      if (fallback) t.label = node.id;
      else if (tab.label) t.label = tab.label;
      if (tab.layout) t.layout = tab.layout;
      if (tab.gridCols != null) t.grid_cols = tab.gridCols;
      // In composite mode the tree is authoritative. Derive the flat list on
      // every save so drag/drop layout edits cannot create an unpublished,
      // invalid draft whose tree references an unknown tab material.
      const slotIds = tab.layout === 'composite' && tab.composite_layout
        ? collectCompositeSlotIds(tab.composite_layout)
        : tab.slots.map((slot) => slot.id);
      t.slots = slotIds.map((id) => ({ id }));
      if (tab.composite_tab_position) t.composite_tab_position = tab.composite_tab_position;
      if (tab.composite_layout != null) t.composite_layout = tab.composite_layout;
      if (tab.composite_behavior != null) t.composite_behavior = tab.composite_behavior;
      if (tab.actions?.length) t.actions = tab.actions;
      return t;
    });

    doc.ui = uiDoc;
  }

  if (model.i18n) doc.i18n = model.i18n;

  return jsYaml.dump(doc, {
    indent: 2,
    lineWidth: 120,
    noRefs: true,
    quotingType: '"',
  });
}
