import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type { ToolDefinition } from '@deepseek-ai/dsh-tools'

export type ToolIssue = 'dsh_tool_api_incompatible' | 'dsh_tool_registration_failed'
class UnsupportedToolRegistry extends Error {}

export function toolIssue(error: unknown): ToolIssue {
  return error instanceof UnsupportedToolRegistry ? 'dsh_tool_api_incompatible' : 'dsh_tool_registration_failed'
}

// Keep the SDK structural: the plugin must use the host's services and scopes.
interface Registry {
  schemas?(agent?: Agent): readonly { name: string }[]
  get?(name: string, agent?: Agent): ToolDefinition | undefined
  getAll?(agent?: Agent): readonly ToolDefinition[]
  selectRoot?(agent?: Agent): { bindings?(agent?: Agent): readonly ToolDefinition[] }
}

export function toolDefinitions(tools: Context['tools'], agent?: Agent): readonly ToolDefinition[] {
  const registry: Registry = tools
  if (typeof registry.getAll === 'function') {
    const entries = registry.getAll(agent)
    if (!entries.some(entry => entry.name === 'run_code')) return entries
    // DSH 0.3 PTC exposes only run_code to the model. Its selected root
    // owns the program bindings. Feature-detect this internal accessor and
    // never fall through to a different root or an unfiltered registry.
    const root = registry.selectRoot?.(agent)
    if (typeof root?.bindings !== 'function') throw new UnsupportedToolRegistry()
    return root.bindings(agent)
  }
  if (typeof registry.schemas !== 'function' || typeof registry.get !== 'function') throw new UnsupportedToolRegistry()
  const definitions: ToolDefinition[] = []
  for (const { name } of registry.schemas(agent)) {
    const definition = registry.get(name, agent)
    if (definition) definitions.push(definition)
  }
  return definitions
}

export function canReturnResult(tools: Context['tools'], agent: Agent): boolean {
  try {
    if (tools.get?.('structured_output', agent)) return true
    return toolDefinitions(tools, agent).some(tool => tool.name === 'structured_output')
  } catch { return false }
}
