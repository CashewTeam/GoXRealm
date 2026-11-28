import { Schema } from './config-schema.js'

export const name = 'vrm-bot-mcp'
export const inject = ['mcpManager']

export const Config = Schema.object({
  url: Schema.string().pattern(/^https?:\/\/[^\s/#?@]+(?:[/?][^\s#]*)?$/i)
    .default('http://127.0.0.1:25600/mcp').volatile(),
  tokenRef: Schema.union([
    Schema.const('VRM_BOT_MCP_TOKEN'),
    Schema.const('VRM_BOT_MCP_ALT_TOKEN'),
  ]).default('VRM_BOT_MCP_TOKEN').volatile(),
})

export function apply(ctx, config) {
  let unregister
  function connect() {
    unregister?.()
    unregister = ctx.mcpManager.register('vrm-bot', {
      transport: 'streamable-http',
      url: config.url.get(),
      headers: { Authorization: 'Bearer ${credential:' + config.tokenRef.get() + '}' },
      toolCallTimeoutMs: 60000,
      startupTimeoutMs: 15000,
    })
  }

  ctx.effect(() => {
    connect()
    return () => unregister?.()
  }, 'VRM Bot MCP registration')
  ctx.on('loader/volatile-update', () => connect())
}
