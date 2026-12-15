export type HasUnread = boolean

declare module 'claude-code' {
  interface PluginState {
    'bubble': { hasUnread: HasUnread }
  }
}
