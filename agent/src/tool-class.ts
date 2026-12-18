import { defineTool } from '@earendil-works/pi-durable'

export const TOOL_CLASSES = ['read', 'write', 'destructive', 'external', 'browser', 'computer'] as const

export type ToolClass = (typeof TOOL_CLASSES)[number]

const classes = new WeakMap<object, ToolClass>()

export function isToolClass(value: unknown): value is ToolClass {
  return (TOOL_CLASSES as readonly unknown[]).includes(value)
}

export function classedTool(toolClass: ToolClass): typeof defineTool {
  if (!isToolClass(toolClass)) throw new Error(`unknown tool class ${String(toolClass)}`)
  return ((registration: Parameters<typeof defineTool>[0]) => {
    const tool = defineTool(registration)
    classes.set(tool, toolClass)
    return tool
  }) as typeof defineTool
}

export function toolClassOf(tool: object): ToolClass | undefined {
  return classes.get(tool)
}
