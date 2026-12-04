"""Host-owned evidence of the inputs actually exposed to a workflow worker."""
import copy


def workflow_reuse_scope(ctx, *, ambient_context=False):
    """Only frozen inline inputs can currently prove a closed dependency scope.

    Tools remain unchanged. Core separately checks every executed tool against
    this scope; a declaration alone never grants reuse.
    """
    params = ctx.params
    inputs = params.get('remote_inputs') or {}
    bindings = params.get('remote_input_bindings') or {}
    transports = params.get('remote_input_transports') or {}
    types = params.get('remote_input_types') or {}
    closed = (ctx.agent_type == 'workflow_step' and not ambient_context
              and set(inputs) == set(bindings)
              and set(inputs).issubset(ctx.input_slots)
              and all(transports.get(key) == 'value' and types.get(key) in {'text', 'json'}
                      for key in inputs))
    witnesses = []
    for material, binding in bindings.items():
        for item in binding if isinstance(binding, list) else [binding]:
            if not isinstance(item, dict) or not item.get('source_revision_id'):
                closed = False
                continue
            witnesses.append({'material_id': material, 'revision_id': item['source_revision_id'],
                              'bind_as': item.get('bind_as') or ''})
    return {'version': 1, 'closed': bool(closed), 'inputs': witnesses}


def stamp_workflow_reuse_scope(ctx, result):
    """Metadata belongs beside the tool result, never inside model/tool content."""
    if ctx.agent_type == 'workflow_step':
        result['workflow_input_scope'] = copy.deepcopy(
            getattr(ctx, 'workflow_input_scope', {'version': 1, 'closed': False, 'inputs': []}),
        )
    return result


def artifact_tool_names_shadowed(tools):
    """A package tool with a framework name is not the framework implementation."""
    from lazymind.chat.engine.subagent import tools as artifacts
    names = ('get_artifact', 'find_artifact', 'list_artifacts', 'save_artifacts',
             'patch_artifact', 'discard_draft')
    trusted = {name: getattr(artifacts, name) for name in names}
    return any(getattr(tool, '__name__', '') in trusted
               and tool is not trusted[tool.__name__] for tool in tools)
