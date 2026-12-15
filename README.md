# herdr-kakaotalk-watcher

A small 💬 that tells you, while you work in Claude Code and Herdr, that one specific person has sent you a KakaoTalk message you have not read yet, and a Herdr window to read that chat and answer without leaving your work. No names on screen, ever.

[한국어 설명은 아래에 있습니다.](#한국어)

## What it does

You pick one person (for example your partner) in a `.env` file. While your 1:1 KakaoTalk chat with that person has unread messages:

```
 Claude Code (any terminal)
 ┌─────────────────────────────────────────────────────────┐
 │ ✻ Pondering… (8s · esc to interrupt) 💬                  │  ← after the working word
 │                                                          │
 │ 💬 ✻ main  my-repo                                       │  ← front of the status line
 └─────────────────────────────────────────────────────────┘

 Herdr
                                            ┌─────────┐
                                            │ 💬      │  ← Herdr's own toast + "done" sound,
                                            └─────────┘     once per new unread
```

The 💬 in Claude Code stays while the chat is unread and disappears within a few seconds after you read it in KakaoTalk. The Herdr toast appears once each time the chat goes from read to unread.

Click the toast, or open Herdr's command palette and pick **💬**, and a small window shows the messages that came after your last reply and lets you answer:

```
 ┌──────────────────────────────────────┐
 │ 💬               Enter send · Esc close │
 │ ┌─────────────────────┐              │
 │ │ Dinner at 7?  18:02 │              │
 │ └─────────────────────┘              │
 │ ┌─────────────────────────┐          │
 │ │ Bring an umbrella 18:03 │          │
 │ └─────────────────────────┘          │
 │                                      │
 │ ┌──────────────────────────────────┐ │
 │ │ Reply                            │ │
 │ └──────────────────────────────────┘ │
 └──────────────────────────────────────┘
```

Only the messages after your last reply are shown: the ones still waiting for an answer. With none, the window says `no new messages`. The other person's messages sit on the left, yours on the right. It is a Herdr window: it stays open (a click beside it does not close it) and can be dragged. While the keyboard is in the window, Esc closes it, whether or not the field has the keyboard; a press anywhere in the window puts the keyboard back in the field. If the keyboard went elsewhere, pick **💬** in the command palette again: that reopens the window in its place with the keyboard in the field. The field has the keyboard when the window opens, so it works without a mouse: Enter sends, Shift+Enter starts a new line. A reply always goes to the watched chat and nowhere else. While it is sent, the KakaoTalk window comes to the front for a second or two, then the app you were in comes back.

## How it works

```
 KakaoTalk for Mac
 local DB (SQLCipher, encrypted)
        │  read-only, every 3 s stat / query on change (at least every 60 s)
        ▼
 kakao-unread-watcher            launchd agent, the ONLY process with Full Disk Access
 (Go, this repo)                 (and, for replies, Accessibility)
        │                        asks sqlcipher: "does the 1:1 chat with WATCH_SENDER have
        │                        unread messages?" and reads that chat's last 20 messages
        │
        ├──► ~/Library/Caches/kakao-unread/state.json      {"unread": true, "aliveAt": …}
        │            │
        │            ▼
        │      Claude Code mod "bubble" (claude-mod/bubble)
        │      reads the file every 3 s → 💬 in the status line and after the working word
        │
        ├──► on each read → unread change: herdr-app do mod.open --name bubble-toast
        │      → Herdr mod "bubble-toast": toast "💬" + sound; a click opens "bubble-reply"
        │
        └──◄► ~/Library/Caches/kakao-unread/watcher.sock   (owner-only Unix socket)
                     ▲
                     │  kakao-unread-watcher -client messages | send
                     │
               Herdr mod "bubble-reply" (herdr-mod/bubble-reply): the reply window
               a send → the watcher drives KakaoTalk's window (Accessibility API):
               open the chat, put the text in, Enter, close the chat window
```

1. The watcher finds the KakaoTalk DB file and derives its key from the Mac's hardware UUID and your KakaoTalk user id (ported from [kakaocli](https://github.com/silver-flight-group/kakaocli)). A user id is accepted only when it reproduces the DB file name exactly.
2. It runs `sqlcipher -readonly` with the key on stdin and selects, for each 1:1 chat, the unread count and the other person's display name, friend nickname and nickname. The name is compared in Go, so no outside text reaches SQL. With each reading it also loads the matched chat's last 20 messages into memory.
3. It writes one boolean plus a heartbeat (`aliveAt`) to the state file. The Claude Code mod shows 💬 only when the heartbeat is fresh (under 30 s) and there is no error.
4. The reply window runs the watcher's client mode, which talks to the running watcher over the socket, and shows the messages after your last reply. Herdr's `exec` cannot write to a program's stdin, so the window passes the reply text as base64 in `-text-b64`.
5. To send, the watcher calls the macOS Accessibility API itself, in its own process, as kakaocli does (`send.go`, `ax.go`, `ax_darwin.go`). It does what kakaocli's `send` does: bring KakaoTalk to the front, close other chat windows, open the Chats tab, find the chat's row, open it, set the text as the input field's value and press Enter, then close the chat window. On top of that it requires exactly one row of the chat list to hold a text that reads one of the person's names exactly (whatever the text's accessibility identifier) and stops when a row cannot be read, presses Enter on the row only once it reads back as selected, checks the opened window's title, presses Enter in the chat only once the input field reads back exactly your text (otherwise it empties the field), refuses to press any key, click or scroll when KakaoTalk does not have the keyboard, and returns you to the app you were in. Your clipboard is not used. Each step's time goes to the log (`send step: list 120ms`), by step name only, and a send that runs past 45 seconds stops before its last Enter.

## Privacy and security

- **Read-only DB.** The DB is opened with `sqlcipher -readonly`; the watcher never writes to KakaoTalk's files.
- **The key stays inside.** It is derived in memory and passed to `sqlcipher` on stdin, never as a command-line argument (which `ps` would show), never written to disk, and removed from any `sqlcipher` error text before it is logged.
- **Only the watched chat is read.** The query reads unread counts and names of 1:1 chats, and the text of the last 20 messages of the one watched chat. Nothing of other chats' contents is read.
- **Message text stays in memory and in the reply window.** The watcher keeps those 20 messages in memory only; they are never written to a file or a log. They leave the watcher only through the socket (folder 0700, socket 0600, so only your user can connect) and are shown only inside the reply window while it is open. The log has one line per send attempt, `send: ok` or `send failed: <reason>`, never the text.
- **One boolean in the state file.** The state file (mode 0600, in a 0700 folder) holds `unread`, `aliveAt` and, on failure, an `error` text that never contains the person's name. The Herdr toast is the 💬 character alone. The Claude Code mod logs only `💬 source down`, `💬 source error` or `💬 state unreadable`. The reply window shows the messages and their times (the other person's on the left, yours on the right), and its errors name no app or person.
- **A reply goes to one chat only.** The socket protocol has no field for a recipient: the watcher sends to the chat it is watching. `-send-test` sends one fixed line to your own self chat ("나와의 채팅"), never to a person.
- **Reply text on the command line.** Because Herdr's `exec` has no stdin, the reply text is a base64 argument of the short-lived `kakao-unread-watcher -client send` process for the few seconds of a send. Other user accounts on the same Mac can read process arguments; on a Mac only you use, this does not matter.
- **No network.** The watcher opens no network connection. It runs local programs only: `sqlcipher`, `ioreg` (to read the hardware UUID) and `herdr-app`. Replies use the Accessibility API inside the watcher itself.
- **The name stays out of git.** It lives in `.env`, which `.gitignore` excludes. The launchd plist names the `.env` file, not the person.
- **Why only one binary gets Full Disk Access.** Full Disk Access opens all protected data on the Mac: Mail, Messages, Safari history and every app's private container. macOS grants it per program, and a program started from a terminal is judged by the app that started it. If Herdr or a terminal app had Full Disk Access, every shell, every Claude Code session, every tool an agent runs and every package install script started there would have it too. Here exactly one small binary that you built from this source holds it; it has one job and no network access, and everything else only reads its output.
- **Accessibility, for replies.** Accessibility lets a program operate other apps' windows: click, type, read what is on screen. The watcher needs it to enter a reply into KakaoTalk, and it makes those calls itself, so this one grant is all a reply needs. The same rule applies: grant it to `~/.local/bin/kakao-unread-watcher` only. Without it everything else still works; only sending fails, with the message `accessibility permission missing`, before anything in KakaoTalk is read or touched.
- **Therefore: do not give Full Disk Access or Accessibility to Herdr, Terminal, iTerm, Ghostty or any other terminal.**

## Requirements

- macOS (Apple Silicon or Intel)
- KakaoTalk for Mac, signed in
- Go 1.25 or later (`brew install go`)
- Xcode Command Line Tools, for the C compiler the build needs (`xcode-select --install`)
- sqlcipher: `brew install sqlcipher`
- [Herdr](https://herdr.app) with its `herdr-app` command on your PATH
- [Claude Code](https://claude.com/claude-code)

## Install

```sh
git clone https://github.com/jadewon/herdr-kakaotalk-watcher
cd herdr-kakaotalk-watcher
cp .env.example .env
# edit .env: WATCH_SENDER=<the person's name exactly as KakaoTalk shows it>
./install.sh
```

`install.sh` (no sudo; safe to run again after every `git pull`):

1. checks for `go`, a C compiler, `sqlcipher`, `herdr-app` and a non-empty `WATCH_SENDER` in `.env`;
2. builds the watcher, signs it ad hoc (`codesign -s -`) and installs it to `~/.local/bin/kakao-unread-watcher`;
3. links `~/.config/herdr-app/mods/bubble-toast` and `~/.config/herdr-app/mods/bubble-reply` to `herdr-mod/` in this repo (an existing folder there is moved to a backup under `/tmp` first);
4. writes `~/Library/LaunchAgents/com.jadewon.kakao-unread-watcher.plist` and (re)starts the agent;
5. prints the steps that are yours:

**Full Disk Access.** System Settings › Privacy & Security › Full Disk Access › **+**, press **⌘⇧G**, type `~/.local/bin/kakao-unread-watcher`, add it. After every rebuild, remove the entry (**−**) and add it again: an ad-hoc signature changes with each build, and macOS no longer matches the old entry.

**Accessibility (for replies).** System Settings › Privacy & Security › Accessibility › **+**, press **⌘⇧G**, type `~/.local/bin/kakao-unread-watcher`, add it, and re-add it after every rebuild in the same way. To check, send one fixed line to your own self chat (never to a person):

```sh
~/.local/bin/kakao-unread-watcher -send-test
```

**Claude Code mod.**

```sh
claude plugin marketplace add /path/to/herdr-kakaotalk-watcher
claude plugin install bubble@herdr-kakaotalk-watcher --scope user
```

Then run `/reload-plugins` in any Claude Code session that is already open. The mod is read straight from this folder, so a `git pull` plus `/reload-plugins` updates it.

Keep the clone where it is: the launchd agent reads its `.env`, and all three mods are read from it. If you move it, run `./install.sh` and the two plugin commands again.

## Configuration

`.env` (copy of `.env.example`, ignored by git):

```sh
# Exact match against the person's display name, your friend nickname for
# them, or their nickname, as KakaoTalk shows it.
WATCH_SENDER=홍길동
```

- One `KEY=VALUE` per line; lines starting with `#` are comments; `export ` in front is allowed.
- Quote the value (`"..."` or `'...'`) if it contains ` #`; quoted text is taken literally.
- The watcher reads `.env` again every 3 seconds, so an edit applies without a restart.

Watcher flags (the plist sets `-env`, `-sqlcipher` and `-herdr-app` for you):

| flag | default | meaning |
|---|---|---|
| `-env` | none | absolute path of the `.env` file; required unless `-sender` is given |
| `-sender` | none | the name, overriding `-env` (handy for a quick test) |
| `-check-env` | | resolve the name and exit 0, or exit 1 with the reason; never prints the name |
| `-once` | | query once, print `{"unread": …}`, exit |
| `-out` | `~/Library/Caches/kakao-unread/state.json` | state file the Claude Code mod reads |
| `-sock` | `~/Library/Caches/kakao-unread/watcher.sock` | socket the reply window talks to |
| `-interval` | `3s` | how often the DB files are checked for changes |
| `-force` | `60s` | query at least this often even without a change |
| `-sqlcipher` | `/opt/homebrew/bin/sqlcipher` | sqlcipher CLI |
| `-herdr-app` | `~/.local/bin/herdr-app` | herdr-app CLI; empty turns the toast off |
| `-toast-mod` | `bubble-toast` | Herdr mod that shows the toast |
| `-client messages` | | ask the running watcher for the last messages, print the JSON reply |
| `-client send` | | send a reply (text on stdin, or `-text-b64 <base64>`); exit 1 on failure |
| `-send-test` | | ask the running watcher to send one fixed line to your self chat |
| `-ax-dump` | | print, as one JSON object, what the reply's row matcher sees in KakaoTalk's open main window; sends, presses and prints no names or text (see Troubleshooting) |

Socket protocol, one JSON object per line: `{"op":"messages"}` → `{"messages":[{"text","at","me"}]}`; `{"op":"send","text":"…"}` → `{"ok":true,"error":""}`. Text is trimmed, must not be empty and may be at most 2000 characters. Sends run one at a time.

## Uninstall

```sh
launchctl bootout gui/$(id -u)/com.jadewon.kakao-unread-watcher
rm ~/Library/LaunchAgents/com.jadewon.kakao-unread-watcher.plist
rm ~/.local/bin/kakao-unread-watcher
rm ~/.config/herdr-app/mods/bubble-toast ~/.config/herdr-app/mods/bubble-reply   # the links only
claude plugin uninstall bubble@herdr-kakaotalk-watcher
claude plugin marketplace remove herdr-kakaotalk-watcher
rm -r ~/Library/Caches/kakao-unread
```

Then remove `kakao-unread-watcher` from System Settings › Privacy & Security › Full Disk Access and › Accessibility.

## Troubleshooting

Start with the state file and the log:

```sh
cat ~/Library/Caches/kakao-unread/state.json
tail ~/Library/Logs/kakao-unread-watcher.log
~/.local/bin/kakao-unread-watcher -env "$PWD/.env" -once     # one query, printed
~/.local/bin/kakao-unread-watcher -client messages           # what the reply window gets (it shows those after your last reply)
```

Each send attempt adds one line to the log: `send: ok`, or `send failed: <reason>` with a reason from the table below (without the `not sent:` prefix). Before it, one `send step: <step> <ms>ms` line per step (`ready`, `front`, `close-others`, `tab`, `list`, `open`, `window`, `focus`, `text`, `enter`, `restore`) shows where the time went. The text and the person's name are never logged.

`error` values in the state file:

| error | meaning and fix |
|---|---|
| `WATCH_SENDER not set` | `.env` has no `WATCH_SENDER`, or it is empty. Set it; no restart needed. |
| `cannot read env file: …` | the `.env` named in the plist is missing or unreadable (repo moved or deleted?). Run `./install.sh` from the repo. |
| `env file: line N: …` | line N of `.env` is not `KEY=VALUE`, or a quote is not closed. |
| `cannot list KakaoTalk DB folder (Full Disk Access?): …` | Full Disk Access is missing, usually lost after a rebuild. Remove and re-add the binary in System Settings. |
| `no KakaoTalk DB file` | KakaoTalk for Mac has never been signed in on this Mac. |
| `userId not found (no candidate reproduces the DB file name)` | the account could not be identified; open KakaoTalk once, then wait for the next pass. |
| `ioreg: …` / `IOPlatformUUID not found` | the hardware UUID could not be read. |
| `sqlcipher not found at …` | `brew install sqlcipher`, then run `./install.sh` again. |
| `sqlcipher: …` | sqlcipher refused the DB, for example after a KakaoTalk update changed its format. |
| `sqlcipher output not understood` / `sqlcipher json: …` | unexpected sqlcipher output; check the sqlcipher version. |
| `no 1:1 chat with WATCH_SENDER` | no 1:1 chat matches the name exactly. Check spelling, spaces and which of the three names you used. |

In Claude Code the mod reports one line when its state changes:

- `💬 source down`: the watcher has not written for 30 s. Check `launchctl print gui/$(id -u)/com.jadewon.kakao-unread-watcher` and the log.
- `💬 source error`: the state file has an `error`; see the table above.
- `💬 state unreadable`: the state file is missing or not JSON; the watcher has not run yet.

In the reply window:

| shown | meaning and fix |
|---|---|
| `watcher not running` / `watcher not installed` | the agent is not running or the binary is missing; run `./install.sh`. |
| `messages unavailable` | the watcher has no reading of the chat yet, or its last reading failed; see the state file. |
| `full disk access missing` | macOS refused the watcher's DB read: its Full Disk Access entry is missing or belongs to an older build. In System Settings › Privacy & Security › Full Disk Access remove `kakao-unread-watcher` with − and add `~/.local/bin/kakao-unread-watcher` again (needed after every run of `install.sh`). |
| `not sent: full disk access missing` | the same: the watcher cannot read the chat, so it does not know where to send. Re-add it under Full Disk Access as above. |
| `not sent: accessibility permission missing` | the watcher has no Accessibility grant, or its entry belongs to an older build: in System Settings › Privacy & Security › Accessibility remove `kakao-unread-watcher` with − and add `~/.local/bin/kakao-unread-watcher` again (needed after every run of `install.sh`). Nothing in KakaoTalk was read or touched. If it still shows right after re-adding, restart the watcher: `launchctl kickstart -k gui/$(id -u)/com.jadewon.kakao-unread-watcher`. |
| `not sent: chat app not running` / `not sent: chat app not signed in` / `not sent: chat app window not found` | open KakaoTalk and sign in. |
| `not sent: chat list not found` / `not sent: input field not found` | KakaoTalk's window did not have the expected layout (an update may have changed it); nothing was sent. |
| `not sent: chat list unreadable` | a row of the chat list could not be read in time, so it could not be ruled out as a second match; nothing was sent. Try again; if it persists, run `-ax-dump` (below) and look at `readErrors`. |
| `not sent: send took too long` | the send passed its 45-second limit before its last Enter; nothing was sent. The log's `send step:` lines show which step was slow. |
| `not sent: chat not found in the list` | the chat list shows the person under a name other than the three names in the DB, or the row is not loaded; scroll the chat list to it once. If it persists, run `-ax-dump` (below) to see what the matcher finds. |
| `not sent: more than one chat matches` | two rows carry that exact name; nothing was sent. |
| `not sent: chat not loaded` | the watcher has not read the chat yet (just started, or the last DB read failed); wait a few seconds and try again. |
| `not sent: chat window did not open` | KakaoTalk did not open the chat window in time; nothing was sent. Try again. |
| `not sent: chat window title unreadable` | the opened window's title could not be read, so it could not be proven to be the watched chat; it was closed and nothing was sent. |
| `not sent: chat window is not the watched chat` | the window that opened has another title; it was closed and nothing was sent. |
| `not sent: chat app lost focus` | another app had the keyboard during the send; no key, click or scroll was posted there. Try again. |
| `not sent: pasted text unreadable` / `not sent: pasted text did not match` / `not sent: text left in the input` | the input field could not be read back after the text was set in it, or did not hold exactly the text; Enter is pressed only after an exact read-back, so nothing was sent in the first two cases and the field was emptied. The third comes after Enter: check the chat window. |
| `not sent: send failed` | anything else; the log has the line. |

### What the reply sees in KakaoTalk (`-ax-dump`)

When replies fail with `chat not found in the list`, `chat list not found` or `chat list unreadable` (for example after a KakaoTalk update), `-ax-dump` shows what the reply's row matcher sees, without sending anything. It runs the same matcher as a send, in the watcher's own process, and reads KakaoTalk's open windows only: it does not start the app, bring it to the front, open a menu, press a key, click or set any value. It prints one JSON object: `accessibility` (false: re-add the watcher under Accessibility, nothing else is read), `appRunning`, `mainWindow`, `chatsTab`, `list` (each found or not), `nameCount` (names loaded for the person), `rowCount`, `matchCount` (rows that hold one of the names; a send needs exactly 1), `selfMatchCount` (rows of your self chat), `readErrors` (rows that could not be read in time; a send refuses the list while there are any), `timedOut` (true: the dump stopped at its 30-second limit, and the counts cover only the rows read before), `elapsedMs` (how long the dump took), and, for the first 12 rows, an outline of each element: depth, role, identifier, a description only when it is a `badge …` marker such as the self chat's `badge me` (any other description, which can be a person's name, prints as `"<text>"`), the length of its value and whether the value is one of the person's names. No name or message text is printed. Keep KakaoTalk's main window open; it may sit behind other windows.

It needs the watcher's Accessibility permission, which no terminal should have, so run it as a one-off launchd job from the repo folder:

```sh
cat > /tmp/kakao-ax-dump.plist <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>com.jadewon.kakao-ax-dump</string>
  <key>ProgramArguments</key><array>
    <string>$HOME/.local/bin/kakao-unread-watcher</string>
    <string>-env</string><string>$PWD/.env</string>
    <string>-sqlcipher</string><string>$(command -v sqlcipher)</string>
    <string>-ax-dump</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>StandardOutPath</key><string>/tmp/kakao-ax-dump.json</string>
  <key>StandardErrorPath</key><string>/tmp/kakao-ax-dump.err</string>
</dict></plist>
PLIST
launchctl bootstrap gui/$(id -u) /tmp/kakao-ax-dump.plist
sleep 15   # longer on a first start that has to recover the user id
cat /tmp/kakao-ax-dump.json /tmp/kakao-ax-dump.err
launchctl bootout gui/$(id -u)/com.jadewon.kakao-ax-dump
rm /tmp/kakao-ax-dump.plist /tmp/kakao-ax-dump.json /tmp/kakao-ax-dump.err
```

The job runs once and exits; `bootout` unloads it. `names not loaded: …` on stderr means the DB could not be read; the dump still shows the window's structure with `nameCount` 0.

The first start can take several seconds of CPU when the user id has to be recovered from a hash; that happens once per start.

## Disclaimer

This is an unofficial tool, not affiliated with or endorsed by Kakao Corp. It reads the local database of your own KakaoTalk account on your own Mac, read-only, and sends nothing anywhere except the replies you type, which it enters into KakaoTalk's own window like you would. A KakaoTalk update can change the database layout, the key scheme or the window structure and break reading or sending at any time. Use it at your own risk.

## Inspired by

[kakaocli](https://github.com/silver-flight-group/kakaocli) by Silver Flight Group (MIT). The key derivation in `main.go` is ported from its `Sources/KakaoCore/Database/KeyDerivation.swift`, the device UUID and user id discovery from `Sources/KakaoCore/Database/DeviceInfo.swift`, and the send steps in `send.go` and `ax.go`, which call the Accessibility API directly as kakaocli does (`ax_darwin.go`), follow `Sources/KakaoCore/Automation/KakaoAutomator.swift` with `AXHelpers.swift` and `AppLifecycle.swift` (v0.6.0), except that the chat's row is found by its text rather than by the `_NS:18` identifier kakaocli looks for. See [NOTICE](NOTICE).

## License

MIT. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

---

# 한국어

Claude Code 와 Herdr 에서 일하는 동안, 정해 둔 한 사람이 보낸 카카오톡 메시지를 아직 읽지 않았으면 작은 💬 로 알려 주고, 하던 일을 떠나지 않고 그 채팅을 읽고 답할 수 있는 Herdr 창을 줍니다. 화면에는 이름이 나오지 않습니다.

## 하는 일

`.env` 파일에 한 사람(예: 배우자)을 정해 둡니다. 그 사람과의 1:1 카카오톡 채팅에 읽지 않은 메시지가 있는 동안:

```
 Claude Code (어느 터미널이든)
 ┌─────────────────────────────────────────────────────────┐
 │ ✻ Pondering… (8s · esc to interrupt) 💬                  │  ← 작업 중 문구 뒤
 │                                                          │
 │ 💬 ✻ main  my-repo                                       │  ← 상태 줄 맨 앞
 └─────────────────────────────────────────────────────────┘

 Herdr
                                            ┌─────────┐
                                            │ 💬      │  ← Herdr 자체 토스트 + "done" 소리,
                                            └─────────┘     새로 안 읽은 메시지가 생길 때 한 번
```

Claude Code 의 💬 는 안 읽은 상태가 이어지는 동안 남아 있고, 카카오톡에서 읽으면 몇 초 안에 사라집니다. Herdr 토스트는 채팅이 '읽음'에서 '안 읽음'으로 바뀔 때마다 한 번 뜹니다.

토스트를 클릭하거나, Herdr 명령 팔레트를 열어 **💬** 를 고르면 작은 답장 창이 열립니다. 내가 마지막으로 답한 뒤에 온 메시지를 보여 주고 답장을 쓸 수 있습니다:

```
 ┌──────────────────────────────────────┐
 │ 💬               Enter send · Esc close │
 │ ┌──────────────────────┐             │
 │ │ 7시에 저녁 어때? 18:02 │             │
 │ └──────────────────────┘             │
 │ ┌──────────────────────┐             │
 │ │ 우산 챙겨 가     18:03 │             │
 │ └──────────────────────┘             │
 │                                      │
 │ ┌──────────────────────────────────┐ │
 │ │ Reply                            │ │
 │ └──────────────────────────────────┘ │
 └──────────────────────────────────────┘
```

내가 마지막으로 답한 뒤에 온 메시지, 곧 아직 답하지 않은 메시지만 보여 줍니다. 그런 메시지가 없으면 `no new messages` 라고 나옵니다. 상대 메시지는 왼쪽, 내 메시지는 오른쪽에 놓입니다. 답장 창은 Herdr 창이라서 열린 채로 있고 (옆을 클릭해도 닫히지 않습니다) 끌어서 옮길 수 있습니다. 키보드가 창 안에 있으면, 입력 칸이 키보드를 받고 있든 아니든 Esc 로 닫힙니다. 창 안 아무 곳이나 누르면 키보드가 입력 칸으로 돌아갑니다. 키보드가 다른 곳으로 갔다면 명령 팔레트에서 **💬** 를 다시 고르세요. 창이 같은 자리에 다시 열리고 입력 칸이 키보드를 받습니다. 창이 열리면 입력 칸이 바로 키보드를 받으므로 마우스 없이 쓸 수 있습니다. Enter 는 보내기, Shift+Enter 는 줄바꿈입니다. 답장은 항상 지켜보는 그 채팅으로만 갑니다. 보내는 동안 카카오톡 창이 1~2초 앞으로 나왔다가, 쓰던 앱으로 돌아갑니다.

## 동작 방식

```
 카카오톡 for Mac
 로컬 DB (SQLCipher 암호화)
        │  읽기 전용. 3초마다 파일 변경 확인, 바뀌면 조회 (적어도 60초마다 한 번)
        ▼
 kakao-unread-watcher            launchd 에이전트. 전체 디스크 접근 권한을 가진 유일한 프로세스
 (Go, 이 저장소)                  (답장용 손쉬운 사용 권한도 이 프로세스만)
        │                        sqlcipher 에 묻는 것: "WATCH_SENDER 와의 1:1 채팅에 안 읽은
        │                        메시지가 있나?" 그리고 그 채팅의 최근 메시지 20개
        │
        ├──► ~/Library/Caches/kakao-unread/state.json      {"unread": true, "aliveAt": …}
        │            │
        │            ▼
        │      Claude Code 모드 "bubble" (claude-mod/bubble)
        │      3초마다 이 파일만 읽음 → 상태 줄과 작업 중 문구 뒤에 💬
        │
        ├──► '읽음 → 안 읽음' 마다: herdr-app do mod.open --name bubble-toast
        │      → Herdr 모드 "bubble-toast": 토스트 "💬" + 소리, 클릭하면 "bubble-reply"
        │
        └──◄► ~/Library/Caches/kakao-unread/watcher.sock   (소유자만 쓰는 Unix 소켓)
                     ▲
                     │  kakao-unread-watcher -client messages | send
                     │
               Herdr 모드 "bubble-reply" (herdr-mod/bubble-reply): 답장 창
               보내기 → watcher 가 카카오톡 창을 조작 (손쉬운 사용 API):
               채팅 열기, 텍스트 넣기, Enter, 채팅 창 닫기
```

1. watcher 는 카카오톡 DB 파일을 찾고, Mac 의 하드웨어 UUID 와 카카오톡 사용자 id 로 DB 키를 만듭니다 ([kakaocli](https://github.com/silver-flight-group/kakaocli) 에서 옮겨 왔습니다). 사용자 id 는 DB 파일 이름을 정확히 다시 만들어 낼 때만 받아들입니다.
2. 키를 stdin 으로 넘겨 `sqlcipher -readonly` 를 실행하고, 1:1 채팅마다 안 읽은 개수와 상대의 표시 이름·친구 별명·닉네임을 가져옵니다. 이름 비교는 Go 안에서 하므로 바깥 텍스트가 SQL 에 들어가지 않습니다. 읽을 때마다 일치한 채팅의 최근 메시지 20개도 메모리에 올립니다.
3. 상태 파일에 boolean 하나와 heartbeat(`aliveAt`)를 씁니다. Claude Code 모드는 heartbeat 가 30초 안쪽이고 오류가 없을 때만 💬 를 보여 줍니다.
4. 답장 창은 watcher 의 client 모드를 실행하고, client 는 소켓으로 실행 중인 watcher 와 이야기합니다. 답장 창은 받은 메시지 중 내 마지막 답장 뒤의 것만 보여 줍니다. Herdr 의 `exec` 는 프로그램의 stdin 에 쓸 수 없어서, 답장 창은 답장 텍스트를 base64 로 `-text-b64` 에 넘깁니다.
5. 보낼 때 watcher 는 kakaocli 처럼 macOS 손쉬운 사용 API 를 자기 프로세스 안에서 직접 호출합니다 (`send.go`, `ax.go`, `ax_darwin.go`). 하는 일은 kakaocli 의 `send` 와 같습니다: 카카오톡을 앞으로 가져오고, 다른 채팅 창을 닫고, 채팅 탭을 열고, 그 채팅의 줄을 찾아 열고, 입력 칸의 값으로 텍스트를 넣고 Enter 를 누른 뒤 채팅 창을 닫습니다. 여기에 더해, 채팅 목록에서 상대의 이름 중 하나와 정확히 같은 텍스트를 가진 줄이 딱 한 줄이어야 하고 (그 텍스트의 손쉬운 사용 식별자는 따지지 않습니다) 읽지 못한 줄이 있으면 멈추고, 줄이 선택된 것으로 다시 읽힐 때만 그 줄에서 Enter 를 누르고, 열린 창의 제목을 확인하고, 입력 칸을 다시 읽어 내 텍스트와 정확히 같을 때만 채팅에서 Enter 를 누르고 (다르면 입력 칸을 비웁니다), 카카오톡이 키보드를 받고 있지 않으면 어떤 키도 누르지 않고 클릭이나 스크롤도 하지 않으며, 쓰던 앱으로 돌아갑니다. 클립보드는 쓰지 않습니다. 단계마다 걸린 시간을 단계 이름만으로 로그에 남기고 (`send step: list 120ms`), 45초를 넘긴 보내기는 마지막 Enter 전에 멈춥니다.

## 개인정보와 보안

- **DB 는 읽기 전용.** DB 는 `sqlcipher -readonly` 로 엽니다. watcher 는 카카오톡 파일에 아무것도 쓰지 않습니다.
- **키는 밖으로 나가지 않습니다.** 키는 메모리에서 만들어 stdin 으로만 `sqlcipher` 에 넘깁니다. 명령줄 인자(`ps` 에 보임)로 넘기지 않고, 디스크에 쓰지 않으며, `sqlcipher` 오류 문구를 로그에 남기기 전에 키를 지웁니다.
- **지켜보는 채팅만 읽습니다.** 조회는 1:1 채팅의 안 읽은 개수와 이름, 그리고 지켜보는 채팅 하나의 최근 메시지 20개의 텍스트만 가져옵니다. 다른 채팅의 내용은 읽지 않습니다.
- **메시지 텍스트는 메모리와 답장 창에만 있습니다.** watcher 는 그 20개를 메모리에만 두고 파일이나 로그에 쓰지 않습니다. watcher 밖으로는 소켓(폴더 0700, 소켓 0600 이라 내 사용자만 연결 가능)으로만 나가고, 열려 있는 답장 창 안에서만 보입니다. 로그에는 보내기 시도마다 `send: ok` 또는 `send failed: <이유>` 한 줄만 남고, 텍스트는 남지 않습니다.
- **상태 파일에는 boolean 하나.** 상태 파일(권한 0600, 폴더 0700)에는 `unread`, `aliveAt`, 실패했을 때의 `error` 문구만 있고, 이 문구에 상대 이름은 들어가지 않습니다. Herdr 토스트는 💬 한 글자뿐입니다. Claude Code 모드가 남기는 줄은 `💬 source down`, `💬 source error`, `💬 state unreadable` 셋뿐입니다. 답장 창에는 메시지와 시각만 나오고 (상대 메시지는 왼쪽, 내 메시지는 오른쪽), 오류 문구에도 앱이나 사람 이름이 없습니다.
- **답장은 한 채팅으로만 갑니다.** 소켓 프로토콜에는 받는 사람을 정하는 칸이 없습니다. watcher 는 지켜보는 채팅으로만 보냅니다. `-send-test` 는 고정된 한 줄을 내 "나와의 채팅"으로만 보내며, 사람에게는 보내지 않습니다.
- **답장 텍스트가 명령줄에 잠깐 있습니다.** Herdr 의 `exec` 에 stdin 이 없어서, 보내는 몇 초 동안 답장 텍스트가 짧게 실행되는 `kakao-unread-watcher -client send` 프로세스의 base64 인자로 있습니다. 같은 Mac 의 다른 사용자 계정은 프로세스 인자를 볼 수 있습니다. 혼자 쓰는 Mac 이라면 상관없습니다.
- **네트워크를 쓰지 않습니다.** watcher 는 네트워크 연결을 열지 않습니다. 실행하는 프로그램은 로컬의 `sqlcipher`, `ioreg`(하드웨어 UUID 읽기), `herdr-app` 뿐입니다. 답장은 watcher 안에서 손쉬운 사용 API 로 처리합니다.
- **이름은 git 에 들어가지 않습니다.** 이름은 `.gitignore` 가 제외하는 `.env` 에만 있습니다. launchd plist 에는 사람 이름이 아니라 `.env` 파일 경로가 들어갑니다.
- **왜 바이너리 하나에만 전체 디스크 접근 권한을 주는가.** 전체 디스크 접근 권한은 Mac 의 보호된 데이터 전부(메일, 메시지, Safari 기록, 모든 앱의 개인 컨테이너)를 엽니다. macOS 는 이 권한을 프로그램 단위로 주고, 터미널에서 실행한 프로그램은 그 터미널 앱 기준으로 판단합니다. Herdr 나 터미널 앱에 권한을 주면 거기서 실행되는 모든 셸, 모든 Claude Code 세션, 에이전트가 실행하는 모든 도구, 모든 패키지 설치 스크립트가 같은 권한을 갖게 됩니다. 이 구성에서는 이 소스로 직접 빌드한 작은 바이너리 하나만 권한을 갖습니다. 이 바이너리는 한 가지 일만 하고 네트워크를 쓰지 않으며, 나머지 프로그램은 그 결과만 읽습니다.
- **답장용 손쉬운 사용 권한.** 손쉬운 사용(Accessibility) 권한은 프로그램이 다른 앱의 창을 조작하게 합니다: 클릭, 입력, 화면에 보이는 내용 읽기. watcher 는 카카오톡에 답장을 입력하려고 이 권한이 필요하고, 그 호출을 직접 하므로 답장에 필요한 권한은 이것 하나뿐입니다. 원칙은 같습니다: `~/.local/bin/kakao-unread-watcher` 에만 주세요. 이 권한이 없어도 나머지는 그대로 동작하고, 보내기만 카카오톡에서 아무것도 읽거나 건드리기 전에 `accessibility permission missing` 으로 실패합니다.
- **그러니 Herdr, 터미널, iTerm, Ghostty 등 어떤 터미널에도 전체 디스크 접근 권한이나 손쉬운 사용 권한을 주지 마세요.**

## 필요한 것

- macOS (Apple Silicon 또는 Intel)
- 로그인된 카카오톡 for Mac
- Go 1.25 이상 (`brew install go`)
- 빌드에 필요한 C 컴파일러가 든 Xcode Command Line Tools (`xcode-select --install`)
- sqlcipher: `brew install sqlcipher`
- [Herdr](https://herdr.app) 와 PATH 에 있는 `herdr-app` 명령
- [Claude Code](https://claude.com/claude-code)

## 설치

```sh
git clone https://github.com/jadewon/herdr-kakaotalk-watcher
cd herdr-kakaotalk-watcher
cp .env.example .env
# .env 수정: WATCH_SENDER=<카카오톡에 보이는 그대로의 이름>
./install.sh
```

`install.sh` 는 sudo 없이 돌고, `git pull` 뒤에 다시 실행해도 안전합니다. 하는 일:

1. `go`, C 컴파일러, `sqlcipher`, `herdr-app` 이 있는지, `.env` 의 `WATCH_SENDER` 가 비어 있지 않은지 확인합니다.
2. watcher 를 빌드하고 ad-hoc 서명(`codesign -s -`)한 뒤 `~/.local/bin/kakao-unread-watcher` 에 설치합니다.
3. `~/.config/herdr-app/mods/bubble-toast` 와 `~/.config/herdr-app/mods/bubble-reply` 를 이 저장소의 `herdr-mod/` 로 링크합니다 (그 자리에 폴더가 있으면 먼저 `/tmp` 아래 백업으로 옮깁니다).
4. `~/Library/LaunchAgents/com.jadewon.kakao-unread-watcher.plist` 를 쓰고 에이전트를 (다시) 시작합니다.
5. 직접 해야 할 단계를 출력합니다.

**전체 디스크 접근 권한.** 시스템 설정 › 개인정보 보호 및 보안 › 전체 디스크 접근 권한 › **+**, **⌘⇧G** 를 누르고 `~/.local/bin/kakao-unread-watcher` 를 입력해 추가합니다. 다시 빌드할 때마다 항목을 지우고(**−**) 다시 추가하세요. ad-hoc 서명은 빌드마다 바뀌어서 macOS 가 예전 항목을 새 바이너리와 맞추지 않습니다.

**손쉬운 사용 (답장용).** 시스템 설정 › 개인정보 보호 및 보안 › 손쉬운 사용 › **+**, **⌘⇧G** 를 누르고 `~/.local/bin/kakao-unread-watcher` 를 입력해 추가합니다. 다시 빌드할 때마다 같은 방법으로 다시 추가합니다. 확인은 고정된 한 줄을 내 "나와의 채팅"으로만 보내는 다음 명령으로 합니다 (사람에게는 가지 않습니다):

```sh
~/.local/bin/kakao-unread-watcher -send-test
```

**Claude Code 모드.**

```sh
claude plugin marketplace add /path/to/herdr-kakaotalk-watcher
claude plugin install bubble@herdr-kakaotalk-watcher --scope user
```

이미 열려 있는 Claude Code 세션에서는 `/reload-plugins` 를 실행합니다. 모드는 이 폴더에서 바로 읽으므로 `git pull` 후 `/reload-plugins` 만 하면 갱신됩니다.

클론한 폴더는 그 자리에 두세요. launchd 에이전트가 그 안의 `.env` 를 읽고, 세 모드도 그 폴더에서 읽습니다. 폴더를 옮겼다면 `./install.sh` 와 위 플러그인 명령 두 개를 다시 실행합니다.

## 설정

`.env` (`.env.example` 의 사본, git 제외):

```sh
# 상대의 표시 이름, 내가 붙인 친구 별명, 상대의 닉네임 중 하나와
# 카카오톡에 보이는 그대로 정확히 일치해야 합니다.
WATCH_SENDER=홍길동
```

- 한 줄에 `KEY=VALUE` 하나. `#` 로 시작하는 줄은 주석이고, 앞에 `export ` 를 붙여도 됩니다.
- 값에 ` #` 가 들어가면 `"..."` 또는 `'...'` 로 감싸세요. 따옴표 안은 글자 그대로 읽습니다.
- watcher 는 3초마다 `.env` 를 다시 읽으므로, 고친 내용은 재시작 없이 반영됩니다.

watcher 플래그 (`-env`, `-sqlcipher`, `-herdr-app` 는 plist 가 넣어 줍니다):

| 플래그 | 기본값 | 뜻 |
|---|---|---|
| `-env` | 없음 | `.env` 파일의 절대 경로. `-sender` 가 없으면 필수 |
| `-sender` | 없음 | 이름을 직접 지정 (`-env` 보다 우선, 빠른 시험용) |
| `-check-env` | | 이름을 확인하고 0 으로 끝나거나, 이유를 출력하고 1 로 끝남. 이름은 출력하지 않음 |
| `-once` | | 한 번 조회해 `{"unread": …}` 를 출력하고 끝남 |
| `-out` | `~/Library/Caches/kakao-unread/state.json` | Claude Code 모드가 읽는 상태 파일 |
| `-sock` | `~/Library/Caches/kakao-unread/watcher.sock` | 답장 창이 연결하는 소켓 |
| `-interval` | `3s` | DB 파일 변경을 확인하는 간격 |
| `-force` | `60s` | 변경이 없어도 이 간격마다 한 번은 조회 |
| `-sqlcipher` | `/opt/homebrew/bin/sqlcipher` | sqlcipher CLI |
| `-herdr-app` | `~/.local/bin/herdr-app` | herdr-app CLI. 빈 값이면 토스트를 끔 |
| `-toast-mod` | `bubble-toast` | 토스트를 띄우는 Herdr 모드 |
| `-client messages` | | 실행 중인 watcher 에 최근 메시지를 물어 JSON 답을 출력 |
| `-client send` | | 답장 보내기 (텍스트는 stdin 또는 `-text-b64 <base64>`). 실패하면 1 로 끝남 |
| `-send-test` | | 실행 중인 watcher 에 고정된 한 줄을 "나와의 채팅"으로 보내게 함 |
| `-ax-dump` | | 열려 있는 카카오톡 메인 창에서 답장의 줄 찾기가 보는 것을 JSON 하나로 출력. 보내지 않고, 키를 누르지 않고, 이름이나 텍스트를 출력하지 않음 (문제 해결 참고) |

소켓 프로토콜은 한 줄에 JSON 하나입니다: `{"op":"messages"}` → `{"messages":[{"text","at","me"}]}`, `{"op":"send","text":"…"}` → `{"ok":true,"error":""}`. 텍스트는 앞뒤 공백을 지우고, 비어 있으면 안 되며, 최대 2000자입니다. 보내기는 한 번에 하나씩 처리합니다.

## 제거

```sh
launchctl bootout gui/$(id -u)/com.jadewon.kakao-unread-watcher
rm ~/Library/LaunchAgents/com.jadewon.kakao-unread-watcher.plist
rm ~/.local/bin/kakao-unread-watcher
rm ~/.config/herdr-app/mods/bubble-toast ~/.config/herdr-app/mods/bubble-reply   # 링크만 지움
claude plugin uninstall bubble@herdr-kakaotalk-watcher
claude plugin marketplace remove herdr-kakaotalk-watcher
rm -r ~/Library/Caches/kakao-unread
```

그다음 시스템 설정 › 개인정보 보호 및 보안의 전체 디스크 접근 권한과 손쉬운 사용에서 `kakao-unread-watcher` 를 지웁니다.

## 문제 해결

상태 파일과 로그부터 봅니다:

```sh
cat ~/Library/Caches/kakao-unread/state.json
tail ~/Library/Logs/kakao-unread-watcher.log
~/.local/bin/kakao-unread-watcher -env "$PWD/.env" -once     # 한 번 조회해 출력
~/.local/bin/kakao-unread-watcher -client messages           # 답장 창이 받는 내용 (그중 내 마지막 답장 뒤의 것만 보여 줌)
```

보내기 시도마다 로그에 한 줄이 남습니다: `send: ok`, 또는 아래 표의 이유를 붙인 `send failed: <이유>` (`not sent:` 앞머리 없이). 그 앞에는 단계마다 `send step: <단계> <ms>ms` 한 줄 (`ready`, `front`, `close-others`, `tab`, `list`, `open`, `window`, `focus`, `text`, `enter`, `restore`) 이 남아 시간이 어디서 걸렸는지 보여 줍니다. 텍스트와 상대 이름은 로그에 남지 않습니다.

상태 파일의 `error` 값:

| error | 뜻과 해결 |
|---|---|
| `WATCH_SENDER not set` | `.env` 에 `WATCH_SENDER` 가 없거나 비어 있습니다. 채우면 재시작 없이 반영됩니다. |
| `cannot read env file: …` | plist 에 적힌 `.env` 가 없거나 읽을 수 없습니다 (저장소를 옮기거나 지웠나요?). 저장소에서 `./install.sh` 를 실행하세요. |
| `env file: line N: …` | `.env` 의 N 번째 줄이 `KEY=VALUE` 가 아니거나 따옴표가 닫히지 않았습니다. |
| `cannot list KakaoTalk DB folder (Full Disk Access?): …` | 전체 디스크 접근 권한이 없습니다. 대개 다시 빌드한 뒤 생깁니다. 시스템 설정에서 바이너리를 지우고 다시 추가하세요. |
| `no KakaoTalk DB file` | 이 Mac 에서 카카오톡 for Mac 에 로그인한 적이 없습니다. |
| `userId not found (no candidate reproduces the DB file name)` | 계정을 찾지 못했습니다. 카카오톡을 한 번 열고 다음 확인을 기다리세요. |
| `ioreg: …` / `IOPlatformUUID not found` | 하드웨어 UUID 를 읽지 못했습니다. |
| `sqlcipher not found at …` | `brew install sqlcipher` 후 `./install.sh` 를 다시 실행하세요. |
| `sqlcipher: …` | sqlcipher 가 DB 를 열지 못했습니다. 예: 카카오톡 업데이트로 DB 형식이 바뀐 경우. |
| `sqlcipher output not understood` / `sqlcipher json: …` | sqlcipher 출력이 예상과 다릅니다. sqlcipher 버전을 확인하세요. |
| `no 1:1 chat with WATCH_SENDER` | 이름이 정확히 일치하는 1:1 채팅이 없습니다. 철자, 공백, 세 가지 이름 중 무엇을 썼는지 확인하세요. |

Claude Code 에서는 상태가 바뀔 때 모드가 한 줄을 남깁니다:

- `💬 source down`: watcher 가 30초 동안 파일을 쓰지 않았습니다. `launchctl print gui/$(id -u)/com.jadewon.kakao-unread-watcher` 와 로그를 확인하세요.
- `💬 source error`: 상태 파일에 `error` 가 있습니다. 위 표를 보세요.
- `💬 state unreadable`: 상태 파일이 없거나 JSON 이 아닙니다. watcher 가 아직 실행되지 않았습니다.

답장 창에서:

| 표시 | 뜻과 해결 |
|---|---|
| `watcher not running` / `watcher not installed` | 에이전트가 돌지 않거나 바이너리가 없습니다. `./install.sh` 를 실행하세요. |
| `messages unavailable` | watcher 가 아직 채팅을 읽지 못했거나 마지막 읽기가 실패했습니다. 상태 파일을 보세요. |
| `full disk access missing` | macOS 가 watcher 의 DB 읽기를 거부했습니다. 전체 디스크 접근 권한 항목이 없거나 예전 빌드의 것입니다. 시스템 설정 › 개인정보 보호 및 보안 › 전체 디스크 접근 권한에서 `kakao-unread-watcher` 를 − 로 지우고 `~/.local/bin/kakao-unread-watcher` 를 다시 추가하세요 (`install.sh` 를 실행할 때마다 필요). |
| `not sent: full disk access missing` | 위와 같습니다. watcher 가 채팅을 읽지 못해서 어디로 보낼지 모릅니다. 위처럼 전체 디스크 접근 권한에 다시 추가하세요. |
| `not sent: accessibility permission missing` | watcher 에 손쉬운 사용 권한이 없거나 그 항목이 예전 빌드의 것입니다. 시스템 설정 › 개인정보 보호 및 보안 › 손쉬운 사용에서 `kakao-unread-watcher` 를 − 로 지우고 `~/.local/bin/kakao-unread-watcher` 를 다시 추가하세요 (`install.sh` 를 실행할 때마다 필요). 카카오톡에서는 아무것도 읽거나 건드리지 않았습니다. 다시 추가한 직후에도 계속 나오면 watcher 를 다시 시작하세요: `launchctl kickstart -k gui/$(id -u)/com.jadewon.kakao-unread-watcher`. |
| `not sent: chat app not running` / `not sent: chat app not signed in` / `not sent: chat app window not found` | 카카오톡을 열고 로그인하세요. |
| `not sent: chat list not found` / `not sent: input field not found` | 카카오톡 창의 구성이 예상과 달랐습니다 (업데이트로 바뀌었을 수 있습니다). 아무것도 보내지 않았습니다. |
| `not sent: chat list unreadable` | 채팅 목록의 한 줄을 제때 읽지 못해서, 그 줄이 두 번째 일치가 아니라고 확인할 수 없었습니다. 아무것도 보내지 않았습니다. 다시 시도하세요. 계속되면 아래 `-ax-dump` 를 실행해 `readErrors` 를 보세요. |
| `not sent: send took too long` | 보내기가 마지막 Enter 전에 45초 한도를 넘겼습니다. 아무것도 보내지 않았습니다. 로그의 `send step:` 줄이 어느 단계가 느렸는지 보여 줍니다. |
| `not sent: chat not found in the list` | 채팅 목록에 DB 의 세 이름과 다른 이름으로 나오거나, 그 줄이 아직 로드되지 않았습니다. 채팅 목록을 그 줄까지 한 번 스크롤하세요. 계속되면 아래 `-ax-dump` 로 줄 찾기가 무엇을 보는지 확인하세요. |
| `not sent: more than one chat matches` | 같은 이름의 줄이 둘 이상입니다. 아무것도 보내지 않았습니다. |
| `not sent: chat not loaded` | watcher 가 아직 채팅을 읽지 못했습니다 (막 시작했거나 마지막 DB 읽기가 실패). 몇 초 뒤 다시 시도하세요. |
| `not sent: chat window did not open` | 카카오톡이 제때 채팅 창을 열지 않았습니다. 아무것도 보내지 않았습니다. 다시 시도하세요. |
| `not sent: chat window title unreadable` | 열린 창의 제목을 읽지 못해서 감시 중인 채팅인지 확인할 수 없었습니다. 창을 닫았고 아무것도 보내지 않았습니다. |
| `not sent: chat window is not the watched chat` | 열린 창의 제목이 다릅니다. 창을 닫았고 아무것도 보내지 않았습니다. |
| `not sent: chat app lost focus` | 보내는 중에 다른 앱이 키보드를 받고 있었습니다. 그 앱에는 어떤 키도 누르지 않았고 클릭이나 스크롤도 하지 않았습니다. 다시 시도하세요. |
| `not sent: pasted text unreadable` / `not sent: pasted text did not match` / `not sent: text left in the input` | 텍스트를 넣은 뒤 입력 칸을 다시 읽지 못했거나, 입력 칸에 텍스트가 정확히 들어가지 않았습니다. Enter 는 입력 칸을 다시 읽어 정확히 일치할 때만 누르므로, 앞의 두 경우에는 아무것도 보내지 않았고 입력 칸을 비웠습니다. 세 번째는 Enter 뒤에 생깁니다. 채팅 창을 확인하세요. |
| `not sent: send failed` | 그 밖의 경우. 로그에 해당 줄이 있습니다. |

### 답장이 카카오톡에서 보는 것 (`-ax-dump`)

답장이 `chat not found in the list`, `chat list not found`, `chat list unreadable` 로 실패하면 (예: 카카오톡 업데이트 뒤), `-ax-dump` 로 답장의 줄 찾기가 무엇을 보는지 아무것도 보내지 않고 확인할 수 있습니다. 보내기와 같은 줄 찾기를 watcher 자기 프로세스 안에서 실행하고, 이미 열려 있는 카카오톡 창만 읽습니다: 앱을 실행하거나 앞으로 가져오지 않고, 메뉴를 열지 않고, 키를 누르거나 클릭하지 않고, 어떤 값도 바꾸지 않습니다. 출력은 JSON 하나입니다: `accessibility` (false 이면 손쉬운 사용에 watcher 를 다시 추가하세요. 그 밖에는 아무것도 읽지 않습니다), `appRunning`, `mainWindow`, `chatsTab`, `list` (각각 찾았는지), `nameCount` (상대 이름을 몇 개 읽었는지), `rowCount`, `matchCount` (이름 중 하나를 가진 줄 수. 보내려면 정확히 1 이어야 함), `selfMatchCount` ("나와의 채팅" 줄 수), `readErrors` (제때 읽지 못한 줄 수. 하나라도 있으면 보내기가 목록을 거부함), `timedOut` (true 이면 dump 가 30초 한도에서 멈췄고, 개수는 그 전에 읽은 줄만 셈), `elapsedMs` (dump 에 걸린 시간), 그리고 처음 12줄에 대해 요소마다 깊이, 역할, 식별자, 설명 ("나와의 채팅" 표시인 `badge me` 같은 `badge …` 표시일 때만. 사람 이름일 수 있는 다른 설명은 `"<text>"`), 값의 길이, 값이 상대 이름 중 하나인지. 이름이나 메시지 텍스트는 출력하지 않습니다. 카카오톡 메인 창은 열어 두세요. 다른 창 뒤에 있어도 됩니다.

watcher 의 손쉬운 사용 권한이 필요하고 터미널에는 그 권한을 주면 안 되므로, 저장소 폴더에서 한 번만 도는 launchd 작업으로 실행합니다:

```sh
cat > /tmp/kakao-ax-dump.plist <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>com.jadewon.kakao-ax-dump</string>
  <key>ProgramArguments</key><array>
    <string>$HOME/.local/bin/kakao-unread-watcher</string>
    <string>-env</string><string>$PWD/.env</string>
    <string>-sqlcipher</string><string>$(command -v sqlcipher)</string>
    <string>-ax-dump</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>StandardOutPath</key><string>/tmp/kakao-ax-dump.json</string>
  <key>StandardErrorPath</key><string>/tmp/kakao-ax-dump.err</string>
</dict></plist>
PLIST
launchctl bootstrap gui/$(id -u) /tmp/kakao-ax-dump.plist
sleep 15   # 사용자 id 를 되찾아야 하는 첫 시작이면 더 걸립니다
cat /tmp/kakao-ax-dump.json /tmp/kakao-ax-dump.err
launchctl bootout gui/$(id -u)/com.jadewon.kakao-ax-dump
rm /tmp/kakao-ax-dump.plist /tmp/kakao-ax-dump.json /tmp/kakao-ax-dump.err
```

작업은 한 번 돌고 끝나며, `bootout` 이 작업을 내립니다. stderr 의 `names not loaded: …` 는 DB 를 읽지 못했다는 뜻입니다. 이때도 창의 구조는 `nameCount` 0 으로 출력합니다.

사용자 id 를 해시에서 되찾아야 할 때는 첫 시작에 몇 초 정도 CPU 를 씁니다. 시작할 때 한 번뿐입니다.

## 고지

이 도구는 비공식 도구이며 Kakao Corp. 와 관계가 없고 승인받지 않았습니다. 내 Mac 에 있는 내 카카오톡 계정의 로컬 DB 를 읽기 전용으로 읽고, 내가 쓴 답장 말고는 어디로도 보내지 않습니다. 답장은 사람이 하듯 카카오톡 자체 창에 입력합니다. 카카오톡 업데이트로 DB 구조, 키 방식, 창 구조가 바뀌면 읽기나 보내기가 언제든 동작하지 않을 수 있습니다. 사용에 따른 책임은 사용자에게 있습니다.

## 참고한 프로젝트

Silver Flight Group 의 [kakaocli](https://github.com/silver-flight-group/kakaocli) (MIT). `main.go` 의 키 생성은 kakaocli 의 `Sources/KakaoCore/Database/KeyDerivation.swift` 에서, 기기 UUID 와 사용자 id 찾기는 `Sources/KakaoCore/Database/DeviceInfo.swift` 에서 옮겨 왔고, kakaocli 처럼 손쉬운 사용 API 를 직접 부르는 (`ax_darwin.go`) `send.go` 와 `ax.go` 의 보내기 단계는 `Sources/KakaoCore/Automation/KakaoAutomator.swift` 와 `AXHelpers.swift`, `AppLifecycle.swift` 를 따릅니다 (v0.6.0). 다만 채팅의 줄은 kakaocli 가 찾는 `_NS:18` 식별자가 아니라 텍스트로 찾습니다. [NOTICE](NOTICE) 를 참고하세요.

## 라이선스

MIT. [LICENSE](LICENSE) 와 [NOTICE](NOTICE) 를 참고하세요.
