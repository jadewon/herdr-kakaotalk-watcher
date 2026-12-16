#!/usr/bin/env bash
# Builds and installs the watcher, links the Herdr toast mod and (re)starts the
# launchd agent. Safe to run again after every pull. No sudo.
#
# What it touches:
#   ~/.local/bin/kakao-unread-watcher                        the watcher binary
#   ~/.config/herdr-app/mods/bubble-toast -> <repo>/herdr-mod/bubble-toast
#   ~/.config/herdr-app/mods/bubble-reply -> <repo>/herdr-mod/bubble-reply
#   ~/Library/LaunchAgents/com.jadewon.kakao-unread-watcher.plist
# The Claude Code mod, Full Disk Access and Accessibility are manual steps; they are printed at the end.
set -euo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
LABEL="com.jadewon.kakao-unread-watcher"
NAME="kakao-unread-watcher"
BIN_DIR="$HOME/.local/bin"
BIN="$BIN_DIR/$NAME"
ENV_FILE="$REPO/.env"
MODS_DIR="$HOME/.config/herdr-app/mods"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
LOG="$HOME/Library/Logs/$NAME.log" # not /tmp: a shared, world-writable dir
MARKETPLACE="herdr-kakaotalk-watcher"
DOMAIN="gui/$(id -u)"

die() {
	printf 'install.sh: %s\n' "$*" >&2
	exit 1
}

xml_escape() {
	local s=$1
	s=${s//&/&amp;}
	s=${s//</&lt;}
	s=${s//>/&gt;}
	printf '%s' "$s"
}

[[ "$(uname -s)" == Darwin ]] || die "macOS only"

# 1. Tools
command -v go >/dev/null 2>&1 || die "go not found: install Go from https://go.dev/dl/ or 'brew install go'"
# The watcher calls the Accessibility API through cgo, so the build needs a C compiler.
xcrun --find clang >/dev/null 2>&1 || die "no C compiler: run 'xcode-select --install'"
SQLCIPHER="$(command -v sqlcipher 2>/dev/null)" || die "sqlcipher not found: brew install sqlcipher"
HERDR_APP="$(command -v herdr-app 2>/dev/null)" || die "herdr-app not found: install Herdr and put herdr-app on PATH"

# 2. The person to watch
[[ -f "$ENV_FILE" ]] || die ".env missing: cp .env.example .env, then set WATCH_SENDER in $ENV_FILE"

# 3. Build and sign. -trimpath keeps this machine's paths out of the binary.
BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/$NAME.XXXXXX")"
trap 'rm -rf "$BUILD_DIR"' EXIT
(cd "$REPO" && CGO_ENABLED=1 go build -trimpath -o "$BUILD_DIR/$NAME" .)

# The binary reads .env exactly as the running watcher will; it never prints the name.
"$BUILD_DIR/$NAME" -env "$ENV_FILE" -check-env ||
	die "WATCH_SENDER is empty or unreadable in $ENV_FILE (see .env.example)"

codesign -s - -f -i "$LABEL" "$BUILD_DIR/$NAME"

# 4. Stop the running agent before its binary is replaced.
launchctl bootout "$DOMAIN/$LABEL" 2>/dev/null || true
for _ in $(seq 1 50); do
	launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1 || break
	sleep 0.2
done
launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1 && die "$LABEL is still loaded after bootout"

# 5. Install the binary: copy next to the target, then rename, so a running copy
#    is never overwritten in place (macOS kills a signed binary changed under it).
mkdir -p "$BIN_DIR"
cp "$BUILD_DIR/$NAME" "$BIN.new"
chmod 0755 "$BIN.new"
mv -f "$BIN.new" "$BIN"

# 6. Herdr mods (the toast and the reply window): links to this repo, so a pull updates them.
link_mod() {
	local name=$1 src="$REPO/herdr-mod/$1" dst="$MODS_DIR/$1" backup
	if [[ -L "$dst" ]]; then
		[[ "$(readlink "$dst")" == "$src" ]] || ln -sfn "$src" "$dst"
		return
	fi
	if [[ -e "$dst" ]]; then
		backup="/tmp/$name.backup.$(date +%Y%m%d%H%M%S)"
		mv "$dst" "$backup"
		printf 'Moved the existing %s to %s\n' "$dst" "$backup"
	fi
	ln -s "$src" "$dst"
}
mkdir -p "$MODS_DIR"
link_mod bubble-toast
link_mod bubble-reply

# 7. launchd agent. The plist names the .env file, never the person.
mkdir -p "$(dirname "$PLIST")"
cat >"$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key>
  <array>
    <string>$(xml_escape "$BIN")</string>
    <string>-env</string><string>$(xml_escape "$ENV_FILE")</string>
    <string>-sqlcipher</string><string>$(xml_escape "$SQLCIPHER")</string>
    <string>-herdr-app</string><string>$(xml_escape "$HERDR_APP")</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>StandardErrorPath</key><string>$LOG</string>
</dict>
</plist>
EOF
plutil -lint "$PLIST" >/dev/null || die "the written plist does not parse: $PLIST"
launchctl bootstrap "$DOMAIN" "$PLIST"

cat <<EOF

Installed. These steps are yours:

1. Full Disk Access for the watcher (only this one binary; never Herdr or a terminal):
   System Settings › Privacy & Security › Full Disk Access › +
   press ⌘⇧G, type  ~/.local/bin/$NAME  and add it.
   After every rebuild (every run of this script) remove the entry with − and add it
   again: the ad-hoc signature changes with each build, and macOS then denies the old entry.
   Check it:  cat ~/Library/Caches/kakao-unread/state.json   (no "error" field = working)

2. Accessibility for the watcher, for replies from the 💬 window (it lets the watcher
   operate other apps' windows; the watcher calls the Accessibility API itself to
   enter a reply into the chat's open chat window, so this is the only grant a reply
   needs; keep that chat window open, behind other windows if you like, not minimized):
   System Settings › Privacy & Security › Accessibility › +
   press ⌘⇧G, type  ~/.local/bin/$NAME  and add it. Re-add it after every rebuild too.
   Check it (types and sends nothing):
     ~/.local/bin/$NAME -send-test
   "error":"self chat cannot be identified" = the grant works;
   "error":"accessibility permission missing" = it does not.

3. The Claude Code mod (💬 in the status line):
   claude plugin marketplace add "$REPO"
   claude plugin install bubble@$MARKETPLACE --scope user
   Then run /reload-plugins in any Claude Code session that is already open.
EOF
