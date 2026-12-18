import { defineExtension } from '@earendil-works/pi-durable'
import { num, obj } from '@earendil-works/pi-schema'
import { classedTool } from './tool-class.js'

function pause(name: string, replay: 'safe' | 'unsafe') {
  return classedTool('read')({
    name,
    description: `Wait for ms milliseconds, reporting progress (replay: ${replay})`,
    parameters: obj({ ms: num() }),
    replay,
    execute: async (args, api, context) => {
      const step = 200
      for (let waited = 0; waited < args.ms; waited += step) {
        if (context.abortSignal?.aborted) throw new Error('aborted')
        api.output(`waited ${waited}ms\n`)
        await new Promise((resolve) => setTimeout(resolve, step))
      }
      return { output: [{ type: 'text', text: `paused ${args.ms}ms` }] }
    },
  })
}

export const SpikeTools = defineExtension({
  name: 'spike-tools',
  tools: [pause('pause_safe', 'safe'), pause('pause_once', 'unsafe')],
})
