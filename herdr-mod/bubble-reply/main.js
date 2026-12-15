// The 💬 reply dialog: the watched chat's last messages and a field to answer.
// Opened by clicking the 💬 toast, or by keyboard from the command palette's 💬 entry.
// Enter sends, Shift+Enter starts a new line, Esc closes.
//
// It asks kakao-unread-watcher's client mode, which talks to the running watcher's
// socket: `-client messages` and `-client send`. Herdr's exec cannot write to a
// program's stdin, so the text goes as base64 in `-text-b64`.
// No app or person name appears here: ◀ is the other person, ▶ is you.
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

export default class BubbleReply extends View {
  init(_props, cx) {
    this.messages = [];
    this.status = "loading…";
    this.failed = false;
    this.sending = false;
    this.text = "";
    this.scroll = ScrollHandle.new();
    this.input = TextareaState.new({ placeholder: "Reply", rows: 3 });
    this.input.on("change", () => { this.text = this.input.value(); });
    this.input.on("submit", (e, cx) => {
      if (e?.shift || e?.secondary) return; // Shift+Enter: the field adds the new line itself
      this.submit(cx);
    });
    this.handle = cx.focus_handle();
    this.input.focus();
    cx.timer.after(600, () => this.input.focus());
    if (checking()) return; // herdr-app check runs init for real: no exec there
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
        const grew = reply.messages.length !== this.messages.length ||
          reply.messages.at(-1)?.at !== this.messages.at(-1)?.at;
        this.messages = reply.messages;
        if (!this.sending && !this.failed) this.status = "";
        if (grew && this.messages.length) this.scroll.scroll_to_item(this.messages.length - 1);
      } else if (!this.sending) {
        this.status = reply.error || "messages unavailable";
        this.failed = true;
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
    this.failed = false;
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
        this.failed = true;
        this.input.set_value(text); // give the text back to fix or retry
        this.text = text;
      }
      this.input.focus();
      cx.notify();
      this.load(cx);
      cx.timer.after(3500, (cx) => this.load(cx)); // the sent message reaches the DB a moment later
    });
  }

  key(e, cx) {
    if (e.key === "escape") {
      closeOverlay(props()?.overlay);
      cx.stop_propagation();
    } else if (e.keystroke === "enter") {
      this.submit(cx);
    }
  }

  bubble(m, i, t) {
    const body = v_flex().max_w(400).px(10).py(6).gap(2).rounded(10)
      .bg(m.me ? t.selected : t.raised)
      .child(div().text_size(13).text_color(t.foreground).child(m.text))
      .child(div().text_size(10.5).text_color(t.dim).when(m.me, (el) => el.text_right()).child(clock(m.at)));
    const mark = div().text_size(11).text_color(t.dim).child(m.me ? "▶" : "◀");
    return h_flex().id(`m-${i}`).w_full().gap(6).items_start()
      .when(m.me, (el) => el.justify_end())
      .children(m.me ? [body, mark] : [mark, body]);
  }

  render(_cx) {
    const t = theme();
    return v_flex().id("bubble-reply").track_focus(this.handle).on_key_down((e, cx) => this.key(e, cx))
      .size_full().p(16).gap(10).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().text_size(15).font_semibold().child("💬"))
        .child(div().text_size(11).text_color(t.dim).child("Enter send · Shift+Enter new line · Esc close")))
      .child(v_flex().id("bubble-list").flex_1().min_h(0).gap(8).overflow_y_scrollbar().track_scroll(this.scroll)
        .children(this.messages.map((m, i) => this.bubble(m, i, t))))
      .child(div().h(18).text_size(11.5).text_color(this.failed ? t.blocked : t.dim).child(this.status))
      .child(Textarea.new(this.input).h(76).px(10).py(8).rounded(9).border_1().border_color(t.accent)
        .bg(t.background).text_size(13).text_color(t.foreground));
  }

  async close(_cx) {
    this.input.release();
  }
}
