import { atom, read, update } from 'claude-code'
import type { EngineInterface, Register } from 'claude-code'

import type { HasUnread } from '../types'

// 💬 on the working line (Spinner) and at the front of the status line while the
// watched 1:1 chat has unread messages.
// This mod needs no privacy permission: it only reads the state file that
// kakao-unread-watcher (a launchd agent, the one process with Full Disk Access;
// main.go at the root of this repository) writes every 3 s.
// The person to watch is WATCH_SENDER in the watcher's .env, not a setting here.
const BADGE = '💬'
const STATE_REL = 'Library/Caches/kakao-unread/state.json' // under $HOME, the watcher's -out default
const POLL_MS = 3_000
const STALE_S = 30 // the watcher rewrites aliveAt every 3 s; older means it is down
const hasUnread = atom({ plugin: 'bubble', key: 'hasUnread' } as const, false as HasUnread)

type Watch = { file?: string; lastProblem: string }

async function poll($: EngineInterface, w: Watch): Promise<void> {
  let on = false
  let problem = ''
  try {
    if (w.file === undefined) {
      // Kept only once found: an unset HOME is asked again on the next poll.
      const home = await $.env.get('HOME')
      if (!home) throw new Error('HOME unset')
      w.file = `${home}/${STATE_REL}`
    }
    const s = JSON.parse(String(await $.fs.read(w.file))) as { unread?: boolean; aliveAt?: number; error?: string }
    const age = Date.now() / 1000 - (s.aliveAt ?? 0)
    if (age > STALE_S) problem = 'source down'
    else if (s.error) problem = 'source error'
    else on = s.unread === true
  } catch {
    problem = 'state unreadable'
  }
  // Log lines stay generic on purpose: no app, person or path name may show on screen.
  if (problem && problem !== w.lastProblem) $.ui.log(`💬 ${problem}`)
  w.lastProblem = problem
  await update($, hasUnread, () => on)
}

export const register: Register = on => {
  on('session.start', async ($, e, next) => {
    const w: Watch = { lastProblem: '' }
    void poll($, w)
    $.clock.every(POLL_MS, () => poll($, w))
    return next(e)
  })

  on('ui.render', { component: 'Spinner' }, async ($, e, next) =>
    (await read($, hasUnread))
      ? next({ ...e, props: { ...e.props, suffix: `${e.props.suffix} ${BADGE}` } })
      : next(e),
  )

  on('ui.render', { component: 'StatusLine' }, async ($, e, next) =>
    (await read($, hasUnread))
      ? next({ ...e, props: { ...e.props, text: e.props.text == null ? BADGE : `${BADGE} ${e.props.text}` } })
      : next(e),
  )
}
