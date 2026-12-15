// Run by kakao-unread-watcher (send.go) as: osascript -l JavaScript -e <this file>
// Reads {"names":[...],"self":bool,"text":"..."} on stdin, sends the text to that
// one chat of KakaoTalk for Mac by UI automation and prints "sent".
//
// The steps are kakaocli's `send` (KakaoAutomator.sendMessage with AXHelpers and
// AppLifecycle, v0.6.0): make sure the app runs and shows its main window, bring
// it to the front, close other chat windows, open the Chats tab, find the row,
// select it and press Enter (double-click as the fallback), wait for the chat
// window, find its input field, put the text in, press Enter, close the window.
// Differences, all for safety: the row must match a name exactly and only once,
// the opened window's title must be one of the names, the text is pasted through
// the clipboard (Korean text typed as keystrokes goes through the input method),
// the old clipboard comes back, every key press first checks that the app is
// still in front, and the app that was in front before comes back at the end.
//
// Thrown errors are short and name no app or person: the reply dialog shows them.
ObjC.import('AppKit');
ObjC.import('CoreGraphics');

const BUNDLE = 'com.kakao.KakaoTalkMac';
const MAIN = 'Main Window';
const se = Application('System Events');

function fail(msg) { throw new Error(msg); }

function readStdin() {
  const data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile;
  return ObjC.unwrap($.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding));
}

// ---- accessibility helpers (AXHelpers.swift) ----
function attr(el, name) { try { return el.attributes.byName(name).value(); } catch (e) { return null; } }
function roleOf(el) { try { return el.role(); } catch (e) { return null; } }
function idOf(el) { return attr(el, 'AXIdentifier'); }
function children(el) { try { return el.uiElements(); } catch (e) { return []; } }
function perform(el, action) { try { el.actions.byName(action).perform(); return true; } catch (e) { return false; } }
function closeWindow(w) {
  const b = attr(w, 'AXCloseButton');
  return b ? perform(b, 'AXPress') : false;
}
function center(el) {
  const p = el.position(), s = el.size();
  return { x: p[0] + s[0] / 2, y: p[1] + s[1] / 2 };
}
function mouse(pt, clicks) {
  for (let n = 1; n <= clicks; n++) {
    for (const type of [$.kCGEventLeftMouseDown, $.kCGEventLeftMouseUp]) {
      const ev = $.CGEventCreateMouseEvent($(), type, pt, $.kCGMouseButtonLeft);
      $.CGEventSetIntegerValueField(ev, $.kCGMouseEventClickState, n);
      $.CGEventPost($.kCGHIDEventTap, ev);
      delay(0.02);
    }
  }
}
// Breadth-first, not into scroll areas (the chat list would make it slow).
function findById(root, role, id, maxDepth) {
  let level = [root];
  for (let d = 0; d <= maxDepth && level.length; d++) {
    const next = [];
    for (const el of level) {
      const r = roleOf(el);
      if (r === role && idOf(el) === id) return el;
      if (r !== 'AXScrollArea') next.push(...children(el));
    }
    level = next;
  }
  return null;
}
function chatList(win) {
  for (const area of children(win)) {
    if (roleOf(area) !== 'AXScrollArea') continue;
    for (const t of children(area)) if (roleOf(t) === 'AXTable') return { area, table: t };
  }
  return null;
}
function rowLabel(row) {
  for (const cell of children(row)) {
    if (roleOf(cell) !== 'AXCell') continue;
    for (const c of children(cell)) {
      if (roleOf(c) === 'AXStaticText' && idOf(c) === '_NS:18') return attr(c, 'AXValue');
    }
  }
  return null;
}
function isSelfRow(row) {
  for (const cell of children(row)) {
    if (roleOf(cell) !== 'AXCell') continue;
    for (const c of children(cell)) {
      if (roleOf(c) === 'AXImage' && String(attr(c, 'AXDescription') || '').includes('badge me')) return true;
    }
  }
  return false;
}
function inputField(win) {
  for (const area of children(win)) {
    if (roleOf(area) !== 'AXScrollArea') continue;
    const kids = children(area);
    if (kids.some((k) => roleOf(k) === 'AXTable')) continue; // the message list
    for (const k of kids) if (roleOf(k) === 'AXTextArea') return k;
  }
  return null;
}

// ---- app lifecycle (AppLifecycle.swift) ----
function runningApp() {
  const apps = $.NSRunningApplication.runningApplicationsWithBundleIdentifier(BUNDLE);
  return apps.count > 0 ? apps.objectAtIndex(0) : null;
}
function processOf() {
  const ps = se.processes.whose({ bundleIdentifier: BUNDLE })();
  return ps.length ? ps[0] : null;
}
function windowsOf(proc) { try { return proc.windows(); } catch (e) { return []; } }
function mainWindow(proc) { return windowsOf(proc).find((w) => idOf(w) === MAIN) || null; }
function chatWindows(proc) { return windowsOf(proc).filter((w) => idOf(w) !== MAIN); }
function bringToFront(proc) {
  const app = runningApp();
  if (app) app.activateWithOptions($.NSApplicationActivateAllWindows);
  try { proc.frontmost = true; } catch (e) {}
  delay(0.3);
}
function isFront() {
  const f = $.NSWorkspace.sharedWorkspace.frontmostApplication;
  return !f.isNil() && ObjC.unwrap(f.bundleIdentifier) === BUNDLE;
}
// Every key press goes to the front app: never press one anywhere else.
function assertFront() { if (!isFront()) fail('chat app lost focus'); }
function showMainWindow(proc) {
  try {
    proc.frontmost = true;
    delay(0.3);
    const item = proc.menuBars[1].menuBarItems[0];
    item.click();
    delay(0.3);
    for (const title of ['Open KakaoTalk', '카카오톡 열기']) {
      try { item.menus[0].menuItems.byName(title).click(); return; } catch (e) {}
    }
    se.keyCode(53); // close the menu again
  } catch (e) {}
}
function waitFor(seconds, step, f) {
  const end = Date.now() + seconds * 1000;
  for (;;) {
    const v = f();
    if (v || Date.now() >= end) return v;
    delay(step);
  }
}
function ensureReady() {
  if (!runningApp()) {
    Application(BUNDLE).activate();
    if (!waitFor(15, 0.5, () => runningApp() && processOf() && windowsOf(processOf()).length)) fail('chat app not running');
  }
  const proc = processOf();
  if (!proc) fail('chat app not running');
  let main = mainWindow(proc);
  if (!main) {
    bringToFront(proc);
    main = mainWindow(proc);
  }
  if (!main) {
    showMainWindow(proc);
    main = waitFor(10, 1, () => { bringToFront(proc); return mainWindow(proc); });
  }
  if (!main) fail('chat app window not found');
  const title = String(attr(main, 'AXTitle') || '');
  if (title.toLowerCase().includes('log in') || title === '로그인' || findById(main, 'AXImage', 'Logo', 3)) {
    fail('chat app not signed in');
  }
  return { proc, main };
}

// ---- clipboard ----
function saveClipboard(pb) {
  const saved = [];
  const items = pb.pasteboardItems;
  if (items.isNil()) return saved;
  for (let i = 0; i < items.count; i++) {
    const item = items.objectAtIndex(i);
    const entry = [];
    const types = item.types;
    for (let j = 0; j < types.count; j++) {
      const t = types.objectAtIndex(j);
      const d = item.dataForType(t);
      if (!d.isNil()) entry.push([t, d]);
    }
    saved.push(entry);
  }
  return saved;
}
function restoreClipboard(pb, saved) {
  pb.clearContents;
  if (!saved.length) return;
  const items = $.NSMutableArray.array;
  for (const entry of saved) {
    const item = $.NSPasteboardItem.alloc.init;
    for (const [t, d] of entry) item.setDataForType(d, t);
    items.addObject(item);
  }
  pb.writeObjects(items);
}
const norm = (s) => String(s).replace(/\r\n?/g, '\n').trim();

// ---- send (KakaoAutomator.sendMessage) ----
function run() {
  const job = JSON.parse(readStdin());
  if (!job.text) fail('empty text');
  const names = job.self ? [] : (job.names || []);
  if (!job.self && !names.length) fail('chat not found in the list');

  const before = $.NSWorkspace.sharedWorkspace.frontmostApplication;
  const pb = $.NSPasteboard.generalPasteboard;
  let saved = null;
  let chatWin = null;
  try {
    // 1-2. running, main window shown, in front
    const { proc, main } = ensureReady();
    bringToFront(proc);

    // 3. close other chat windows so the text cannot land in the wrong one
    const others = chatWindows(proc);
    for (const w of others) closeWindow(w);
    if (others.length) delay(0.3);

    // 4. the Chats tab
    const tab = findById(main, 'AXCheckBox', 'chatrooms', 6);
    if (tab) { perform(tab, 'AXPress'); delay(0.3); }

    // 5. the row: exactly one, matched exactly
    const list = chatList(main);
    if (!list) fail('chat list not found');
    const rows = children(list.table).filter((r) => roleOf(r) === 'AXRow');
    const hits = rows.filter((r) => (job.self ? isSelfRow(r) : names.includes(rowLabel(r))));
    if (!hits.length) fail('chat not found in the list');
    if (hits.length > 1) fail('more than one chat matches');
    const row = hits[0];

    // 6. open it: select + Enter, else double-click when the row is on screen.
    //    Enter only once the row reads back as selected: Enter on a selection
    //    that did not take would open whichever row was selected before.
    perform(main, 'AXRaise');
    let selected = false;
    try { row.selected = true; delay(0.2); selected = row.selected() === true; } catch (e) {}
    if (selected) {
      assertFront();
      se.keyCode(36);
      delay(0.5);
    }
    if (!chatWindows(proc).length) {
      const a = list.area.position(), s = list.area.size(), r = row.position(), h = row.size();
      if (r[1] >= a[1] && r[1] + h[1] <= a[1] + s[1]) {
        assertFront();
        mouse(center(row), 2);
      }
    }

    // 7. the chat window
    chatWin = waitFor(5, 0.5, () => chatWindows(proc)[0] || null);
    if (!chatWin) fail('chat window did not open');
    if (!job.self) {
      // Fail closed: an unreadable title cannot prove this is the watched chat.
      const title = attr(chatWin, 'AXTitle');
      if (!title) fail('chat window title unreadable');
      if (!names.includes(title)) fail('chat window is not the watched chat');
    }

    // 8-9. the input field, focused
    const input = inputField(chatWin);
    if (!input) fail('input field not found');
    perform(chatWin, 'AXRaise');
    delay(0.3);
    assertFront();
    try { mouse(center(input), 1); } catch (e) {}
    try { input.focused = true; } catch (e) {}
    delay(0.3);

    // paste, check, Enter
    saved = saveClipboard(pb);
    pb.clearContents;
    pb.setStringForType($(job.text), $.NSPasteboardTypeString);
    assertFront();
    se.keystroke('v', { using: 'command down' });
    delay(0.3);
    // Fail closed: Enter is pressed only when the input reads back exactly the text.
    const pasted = attr(input, 'AXValue');
    if (pasted === null || norm(pasted) !== norm(job.text)) {
      assertFront();
      se.keystroke('a', { using: 'command down' });
      se.keyCode(51); // delete what was pasted
      if (pasted === null) fail('pasted text unreadable');
      fail('pasted text did not match');
    }
    assertFront();
    se.keyCode(36);
    delay(0.5);
    const left = attr(input, 'AXValue');
    if (left !== null && norm(left) !== '') fail('text left in the input');
    return 'sent';
  } finally {
    // 10. close the chat window, give back the clipboard and the front app
    if (chatWin) { delay(0.3); closeWindow(chatWin); }
    if (saved) { delay(0.2); restoreClipboard(pb, saved); }
    if (!before.isNil() && ObjC.unwrap(before.bundleIdentifier) !== BUNDLE) {
      before.activateWithOptions($.NSApplicationActivateAllWindows);
    }
  }
}
