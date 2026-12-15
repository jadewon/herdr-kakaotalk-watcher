import { expect, mock, test } from 'claude-code/testing'
import type { On } from 'claude-code'

const STATUS = {
  plugin: 'bubble',
  component: 'StatusLine',
  props: { text: '✻ main  my-repo', isManaged: false, isWorking: false, maxRows: 5, columns: 130 },
} as const

// Nothing sits beneath the plugin: each hook here stands for the engine.
function world(on: On, env: Record<string, string>) {
  const seen = { logs: [] as string[], paths: [] as string[] }
  let file = ''
  const clock = mock.clock(on, { now: 1_000_000_000 })
  mock.env(on, env)
  on('session.start', (_, e) => ({ cwd: e.cwd }))
  on('ui.log', (_, e) => {
    seen.logs.push(JSON.stringify(e))
    return { value: undefined }
  })
  on('fs.read', (_, e) => {
    seen.paths.push(e.path)
    return { value: file }
  })
  on('ui.render', { component: 'StatusLine' }, ($, e) => {
    const { Text } = $.ui.resolve(e)
    return <Text>{String((e.props as { text: string | null }).text)}</Text>
  })
  const state = (s: object) => { file = JSON.stringify(s) }
  return { seen, clock, state }
}

test('the badge follows the watcher file under $HOME; a stale or failing watcher shows no badge and logs once', async ($, on) => {
  const { seen, clock, state } = world(on, { HOME: '/home/tester' })
  const statusText = async () => {
    const ui = await $.ui.mount({ ...STATUS, surface: 'terminal' })
    const t = (await ui.find({ type: 'Text' }))?.text
    await ui.unmount()
    return t
  }
  const now = () => Math.floor(Date.now() / 1000)

  state({ unread: true, aliveAt: now() })
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await clock.settle()
  expect(seen.paths[0]).toBe('/home/tester/Library/Caches/kakao-unread/state.json')
  expect(await statusText()).toBe('💬 ✻ main  my-repo')

  state({ unread: false, aliveAt: now() })
  await clock.advance(3_000)
  expect(await statusText()).toBe('✻ main  my-repo')

  state({ unread: true, aliveAt: now() - 120 })
  await clock.advance(3_000)
  await clock.advance(3_000)
  expect(await statusText()).toBe('✻ main  my-repo')
  expect(seen.logs.filter(l => l.includes('source down')).length).toBe(1)

  state({ unread: false, aliveAt: now(), error: 'source error' })
  await clock.advance(3_000)
  await clock.advance(3_000)
  expect(seen.logs.filter(l => l.includes('source error')).length).toBe(1)
  expect(seen.paths.every(p => p === '/home/tester/Library/Caches/kakao-unread/state.json')).toBe(true)
})

test('with HOME unset nothing is read, no badge shows, and one generic line is logged', async ($, on) => {
  const { seen, clock, state } = world(on, {})
  state({ unread: true, aliveAt: Math.floor(Date.now() / 1000) })
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await clock.settle()
  await clock.advance(3_000)
  await clock.advance(3_000)
  const ui = await $.ui.mount({ ...STATUS, surface: 'terminal' })
  expect((await ui.find({ type: 'Text' }))?.text).toBe('✻ main  my-repo')
  await ui.unmount()
  expect(seen.paths.length).toBe(0)
  expect(seen.logs.filter(l => l.includes('state unreadable')).length).toBe(1)
})
