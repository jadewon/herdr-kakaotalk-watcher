// The 💬 reply window: the watched chat's messages not yet answered (those after
// your last one) and a field to answer. Opened from the 💬 toast or, by keyboard,
// from the command palette's 💬 entry. A Herdr window: it stays open until Esc,
// whether or not the field has the keyboard. Enter sends, Shift+Enter starts a
// new line.
//
// It asks kakao-unread-watcher's client mode, which talks to the running watcher's
// socket: `-client messages` and `-client send`. Herdr's exec cannot write to a
// program's stdin, so the text goes as base64 in `-text-b64`.
// No app or person name appears here: the other person's messages sit on the
// left, yours on the right.
import { View, div } from "gpui-kit";
import { v_flex, h_flex, TextareaState, Textarea, ScrollHandle } from "gpui-base";
import { exec, home, props, closeOverlay, theme, checking } from "herdr";
import { Buffer } from "buffer";

const watcher = () => `${home()}/.local/bin/kakao-unread-watcher`;

// The watcher prints one JSON line; a broken or missing one reads as an error.
function parse(r) {
  try {
    return JSON.parse(String(r.stdout).trim().split("\n").pop());
  } catch {
    return { ok: false, error: "no reply from the watcher" };
  }
}

function clock(at) {
  const d = new Date(at * 1000);
  const two = (n) => String(n).padStart(2, "0");
  const time = `${two(d.getHours())}:${two(d.getMinutes())}`;
  return d.toDateString() === new Date().toDateString() ? time : `${d.getMonth() + 1}/${d.getDate()} ${time}`;
}

// The messages after your last one: what is still unanswered.
function unanswered(msgs) {
  const last = msgs.findLastIndex((m) => m.me);
  return msgs.slice(last + 1);
}

export default class BubbleReply extends View {
  init(_props, cx) {
    this.messages = [];
    this.loaded = false;
    this.status = "loading…";
    this.loadFailed = false; // the last load failed: its error is the status
    this.sendFailed = false; // the last send failed: its error stays until the next send
    this.sending = false;
    this.text = "";
    this.scroll = ScrollHandle.new();
    this.input = TextareaState.new({ placeholder: "Reply", rows: 2 });
    this.input.on("change", () => { this.text = this.input.value(); });
    this.input.on("submit", (e, cx) => {
      if (e?.shift || e?.secondary) return; // Shift+Enter: the field adds the new line itself
      this.submit(cx);
    });
    this.handle = cx.focus_handle();
    this.input.focus(); // a window does not take the keyboard by itself
    if (checking()) return; // herdr-app check runs init for real: no exec, no timers there
    cx.timer.after(600, () => this.input.focus());
    this.load(cx);
    cx.timer.every(5000, (cx) => this.load(cx)); // the watcher holds the messages in memory; asking is cheap
  }

  load(cx) {
    cx.spawn(async (cx) => {
      let reply;
      try {
        reply = parse(await exec(watcher(), ["-client", "messages"], { timeout: 10000 }));
      } catch {
        reply = { error: "watcher not installed" };
      }
      if (Array.isArray(reply.messages) && !reply.error) {
        const next = unanswered(reply.messages);
        const grew = next.length !== this.messages.length ||
          next.at(-1)?.at !== this.messages.at(-1)?.at;
        this.messages = next;
        this.loaded = true;
        this.loadFailed = false;
        if (!this.sending && !this.sendFailed) this.status = "";
        if (grew && this.messages.length) this.scroll.scroll_to_item(this.messages.length - 1);
      } else if (!this.sending) {
        this.status = reply.error || "messages unavailable";
        this.loadFailed = true;
      }
      cx.notify();
    });
  }

  // Enter, from the field's submit or the key itself: whichever comes first sends,
  // the other finds the field empty or a send running and does nothing.
  submit(cx) {
    const text = (this.text || this.input.value()).trim();
    if (this.sending) return;
    if (!text) {
      this.input.set_value("");
      this.text = "";
      return;
    }
    this.sending = true;
    this.sendFailed = false;
    this.status = "sending…";
    this.input.set_value("");
    this.text = "";
    cx.notify();
    cx.spawn(async (cx) => {
      let reply;
      try {
        const b64 = Buffer.from(text, "utf8").toString("base64");
        reply = parse(await exec(watcher(), ["-client", "send", "-text-b64", b64], { timeout: 90000 }));
      } catch {
        reply = { ok: false, error: "watcher not installed" };
      }
      this.sending = false;
      if (reply.ok) {
        this.status = "sent";
        this.input.set_value(""); // drop a new line the Enter key may have left
      } else {
        this.status = `not sent: ${reply.error || "unknown error"}`;
        this.sendFailed = true;
        this.input.set_value(text); // give the text back to fix or retry
        this.text = text;
      }
      this.input.focus();
      cx.notify();
      this.load(cx);
      cx.timer.after(3500, (cx) => this.load(cx)); // the sent message reaches the DB a moment later
    });
  }

  // Esc closes, Enter sends. Herdr leaves Esc in a window to the mod. The field
  // has its own handler (its wrapper below) and the window's root another, so Esc
  // works with the field focused and with the keyboard elsewhere in the window.
  key(e, cx) {
    if (e.key === "escape") {
      closeOverlay(props()?.overlay);
      cx.stop_propagation();
    } else if (e.keystroke === "enter") {
      this.submit(cx);
    }
  }

  // One line per message where it fits: the time sits after the text, not under it.
  // Line heights in px: a bare number is a multiple of the font size.
  bubble(m, i, t) {
    const body = h_flex().max_w(290).px(8).py(3).gap(6).items_end().rounded(8)
      .bg(m.me ? t.selected : t.raised)
      .child(div().min_w(0).text_size(13).line_height("18px").text_color(t.foreground).child(m.text))
      .child(div().flex_none().text_size(10).line_height("14px").text_color(t.dim).child(clock(m.at)));
    return h_flex().id(`m-${i}`).flex_none().w_full()
      .when(m.me, (el) => el.justify_end())
      .child(body);
  }

  render(_cx) {
    const t = theme();
    const empty = this.loaded && !this.loadFailed && this.messages.length === 0;
    // A press anywhere in the window puts the keyboard back in the field (so Esc
    // and typing work); it is not stopped, so the window can still be dragged.
    return v_flex().id("bubble-reply").track_focus(this.handle).on_key_down((e, cx) => this.key(e, cx))
      .on_mouse_down("left", () => this.input.focus())
      .size_full().p(12).gap(6).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().text_size(14).font_semibold().child("💬"))
        .child(div().text_size(10.5).text_color(t.dim).child("Enter send · Esc close")))
      .child(v_flex().id("bubble-list").flex_1().min_h(0).gap(4).overflow_y_scrollbar().track_scroll(this.scroll)
        .when(empty, (el) => el.child(div().text_size(11.5).text_color(t.dim).child("no new messages")))
        .children(this.messages.map((m, i) => this.bubble(m, i, t))))
      .child(div().h(14).text_size(10.5).text_color(this.loadFailed || this.sendFailed ? t.blocked : t.dim).child(this.status))
      // The field's own key handler (on_key_down is not wired on Textarea itself);
      // a press on the field is stopped so it selects text instead of dragging.
      .child(div().id("bubble-field").on_key_down((e, cx) => {
        if (e.key === "escape") this.key(e, cx);
      }).on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .child(Textarea.new(this.input).h(52).px(8).py(6).rounded(8).border_1().border_color(t.accent)
          .bg(t.background).text_size(13).text_color(t.foreground)));
  }

  async close(_cx) {
    this.input.release();
  }
}
