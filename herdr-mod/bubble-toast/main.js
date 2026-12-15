// Herdr's own toast + "done" sound, then the overlay closes itself.
// Opened by kakao-unread-watcher on each new unread: herdr-app do mod.open --name bubble-toast
// Clicking the toast opens the reply window (bubble-reply); the palette's 💬 entry does the same by keyboard.
// Title is 💬 alone on purpose: no app or person name may show on screen.
import { View, div } from "gpui-kit";
import { notify, playSound, props, closeOverlay, checking } from "herdr";

export default class BubbleToast extends View {
  init(_props, cx) {
    if (checking()) return; // herdr-app check runs init for real: no toast, no sound
    notify({ title: "💬", level: "info", action: { name: "mod.open", args: { name: "bubble-reply" } } }); // body left out: one 💬 only
    playSound("done");
    const id = props()?.overlay;
    if (id != null) closeOverlay(id);
  }

  render(_cx) {
    return div();
  }
}
