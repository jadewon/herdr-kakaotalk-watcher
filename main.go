// kakao-unread-watcher is the only process that holds Full Disk Access for the
// 💬 badge. It reads KakaoTalk's local SQLCipher DB read-only and writes one
// boolean — "the 1:1 chat with WATCH_SENDER has unread messages" — to a small
// JSON file. Claude Code sessions (the `bubble` mod, claude-mod/bubble) read only
// that file and need no privacy permission. When that boolean turns true it also
// raises Herdr's own 💬 toast once (`herdr-app do mod.open --name bubble-toast`;
// the mod is herdr-mod/bubble-toast). No names, message text or keys ever reach a
// file: the state file holds the boolean, a heartbeat and a name-free error. One
// program on purpose: a single thing to manage.
//
// Clicking the toast opens Herdr's reply window (herdr-mod/bubble-reply), which
// stays open until Esc. It asks this process, over an owner-only Unix socket
// (server.go), for the watched chat's last messages, which live in memory only
// (messages.go), shows the ones after your last reply, and asks it to send a
// reply, which this process writes into the watched chat's open chat window and
// sends with that window's send button, through the Accessibility API it calls
// itself (send.go, ax.go, ax_darwin.go) under its own Accessibility permission;
// the chat app is never brought to the front. Each send attempt leaves one log
// line, "send: ok" or "send failed: <reason>", never the text, after one
// "send step: <step> <ms>ms" line per step. -ax-dump runs the same window and
// control finders read-only to show what a send would see.
//
// The person to watch comes from -sender or, normally, from WATCH_SENDER in the
// .env file named by -env (envfile.go). The file is read again on every pass, so
// an edit takes effect without a restart.
//
// Key derivation is ported from kakaocli (silver-flight-group/kakaocli @ v0.6.0,
// MIT; see NOTICE): Sources/KakaoCore/Database/KeyDerivation.swift, and the device
// UUID and userId discovery from Sources/KakaoCore/Database/DeviceInfo.swift. A
// userId is accepted only when it reproduces the DB file name. The key goes to
// sqlcipher on stdin.
package main

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"howett.net/plist"
)

const (
	emptyAccountHash = "31bca02094eb78126a517b206a88c73cfa9ec6f704c7030d18212cace820f025f00bf0ea68dbf3f3a5436ca63b53bf7bf80ad8d5de7d8359d0b7fed9dbc3ab99"
	bruteLimit       = 50_000_000
	marker           = "@@kakao-unread@@"
)

var (
	home      = os.Getenv("HOME")
	container = filepath.Join(home, "Library/Containers/com.kakao.KakaoTalkMac/Data/Library")
	dbDir     = filepath.Join(container, "Application Support/com.kakao.KakaoTalkMac")
	dbNameRe  = regexp.MustCompile(`^[0-9a-f]{78}(\.db)?$`)
)

// State is the whole contract with the bubble mod.
type State struct {
	Unread  bool   `json:"unread"`
	AliveAt int64  `json:"aliveAt"` // unix seconds of the last loop pass; a stale value means the watcher is down
	Error   string `json:"error,omitempty"`
}

func main() {
	senderFlag := flag.String("sender", "", "KakaoTalk name of the person (displayName, friend nickname or nickname, exact); overrides -env")
	envPath := flag.String("env", "", "absolute path of the .env file that holds WATCH_SENDER; required unless -sender is given")
	checkEnv := flag.Bool("check-env", false, "resolve the person's name from -sender/-env and exit: 0 when set, 1 with the reason (the name is never printed)")
	out := flag.String("out", filepath.Join(home, "Library/Caches/kakao-unread/state.json"), "state file the mod reads")
	sock := flag.String("sock", filepath.Join(home, "Library/Caches/kakao-unread/watcher.sock"), "Unix socket that serves the reply window")
	interval := flag.Duration("interval", 3*time.Second, "how often the DB's WAL file is stat'ed")
	forceEvery := flag.Duration("force", 60*time.Second, "query even without a WAL change at least this often")
	sqlcipher := flag.String("sqlcipher", "/opt/homebrew/bin/sqlcipher", "sqlcipher CLI")
	once := flag.Bool("once", false, "query once, print the state, exit")
	herdrApp := flag.String("herdr-app", filepath.Join(home, ".local/bin/herdr-app"), "herdr-app CLI; empty turns the toast off")
	toastMod := flag.String("toast-mod", "bubble-toast", "Herdr mod that shows the 💬 toast")
	clientOp := flag.String("client", "", "talk to the running watcher and print its JSON reply: messages | send (text on stdin, or -text-b64)")
	textB64 := flag.String("text-b64", "", "with -client send: the text, base64 (for callers that cannot write to stdin)")
	sendTest := flag.Bool("send-test", false, "ask the running watcher for its send test; it reports whether the watcher has Accessibility and never types or sends anything (the self chat cannot be identified)")
	axDumpFlag := flag.Bool("ax-dump", false, "print, as one JSON object, what a reply sees in KakaoTalk's open windows (each chat window's input and send button, the main window's chat list), and exit; sends nothing, presses nothing, never brings the app to front, prints no names, titles or message text")
	flag.Parse()

	// Client modes only talk to the socket: no DB, no .env, no permission needed.
	if *sendTest {
		os.Exit(runClient(*sock, request{Op: "send-test"}, os.Stdout))
	}
	if *clientOp != "" {
		req, err := clientRequest(*clientOp, *textB64, os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, "kakao-unread-watcher:", err)
			os.Exit(2)
		}
		os.Exit(runClient(*sock, req, os.Stdout))
	}

	if *senderFlag == "" && *envPath == "" {
		fmt.Fprintln(os.Stderr, "kakao-unread-watcher: -env <path to .env> or -sender <name> is required")
		flag.Usage()
		os.Exit(2)
	}
	sender := func() (string, error) { return resolveSender(*senderFlag, *envPath) }

	if *checkEnv {
		if _, err := sender(); err != nil {
			fmt.Fprintln(os.Stderr, "kakao-unread-watcher:", err)
			os.Exit(1)
		}
		return
	}

	if *axDumpFlag {
		// The names come the way a send gets them; without them the dump still
		// shows the structure (nameCount 0). Run it from launchd so it has the
		// watcher's Accessibility permission, not the terminal's.
		var names []string
		name, err := sender()
		var db, key string
		if err == nil {
			db, key, err = openDB(*sqlcipher)
		}
		if err == nil {
			var c chat
			if c, err = query(*sqlcipher, db, key, name); err == nil {
				names = c.Names
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "kakao-unread-watcher: names not loaded:", err)
		}
		sys := newCGSystem()
		ctx, cancel := context.WithTimeout(context.Background(), dumpBudget)
		out, err := dumpJSON(axDump(ctx, sys, names))
		cancel()
		sys.close()
		if err != nil {
			fmt.Fprintln(os.Stderr, "kakao-unread-watcher:", err)
			os.Exit(1)
		}
		fmt.Println(out)
		return
	}

	if *once {
		name, err := sender()
		var db, key string
		if err == nil {
			db, key, err = openDB(*sqlcipher)
		}
		if err == nil {
			var c chat
			c, err = query(*sqlcipher, db, key, name)
			if err == nil {
				fmt.Printf("{\"unread\": %v}\n", c.Unread)
				return
			}
		}
		fmt.Fprintln(os.Stderr, "kakao-unread-watcher:", err)
		os.Exit(1)
	}

	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err != nil {
		log.Fatal(err)
	}
	live := &liveChat{}
	// The reply socket is an extra: when it cannot open, the badge and toast still run.
	if ln, err := listen(*sock); err != nil {
		log.Printf("socket: %v (the reply window is off)", err)
	} else {
		go serve(ln, &handler{messages: live.messages, send: sendFunc(live, sendViaAX), sendTest: sendTestFunc(sendViaAX)})
	}

	var (
		db, key    string
		lastSig    string
		lastQuery  time.Time
		cur        = State{}
		known      *bool // last successful reading; nil before the first one
		lastSender string
	)
	for ; ; time.Sleep(*interval) {
		next := cur
		next.AliveAt = time.Now().Unix()
		name, err := sender()
		if err != nil {
			// No query without a name; keep the heartbeat so the mod sees a live
			// watcher that reports an error, not a dead one.
			live.clear()
			next.Unread, next.Error = false, err.Error()
			write(*out, &cur, next)
			continue
		}
		if name != lastSender {
			// Another person: the last reading, WAL signature and messages belong to the old one.
			lastSender, lastSig, known = name, "", nil
			live.clear()
		}
		if db == "" {
			if db, key, err = openDB(*sqlcipher); err != nil {
				db = ""
				clearOrBlock(live, err)
				next.Unread, next.Error = false, err.Error()
				write(*out, &cur, next)
				continue
			}
		}
		sig := walSignature(db)
		if sig != lastSig || time.Since(lastQuery) >= *forceEvery {
			c, err := query(*sqlcipher, db, key, name)
			lastQuery = time.Now()
			if err != nil {
				db = "" // re-resolve next pass (DB rotated, app re-installed, permission lost)
				clearOrBlock(live, err)
				next.Unread, next.Error = false, err.Error()
			} else {
				lastSig = sig
				next.Unread, next.Error = c.Unread, ""
				// The reply window's messages: in memory only, refreshed with every reading.
				msgs, merr := loadMessages(*sqlcipher, db, key, c.ID)
				if merr != nil && merr.Error() != live.lastErr() {
					log.Printf("messages: %v", merr)
				}
				live.set(c.Names, msgs, merr)
				var toast bool
				if toast, known = announce(known, c.Unread); toast && *herdrApp != "" {
					go raiseToast(*herdrApp, *toastMod)
				}
			}
		}
		write(*out, &cur, next)
	}
}

// clearOrBlock drops the loaded chat after a failed reading. A refusal by macOS
// (no Full Disk Access for this build) is kept as the reason the window shows.
func clearOrBlock(live *liveChat, err error) {
	if errors.Is(err, fs.ErrPermission) {
		live.block(errNoDiskAccess)
		return
	}
	live.clear()
}

// announce says whether a reading is a new unread: true only when it is unread and
// the last successful reading was not. Failed readings never reach it, so a DB
// hiccup cannot re-announce an unread that was already shown.
func announce(known *bool, unread bool) (bool, *bool) {
	return unread && (known == nil || !*known), &unread
}

func raiseToast(app, mod string) {
	if out, err := exec.Command(app, "do", "mod.open", "--name", mod).CombinedOutput(); err != nil {
		log.Printf("toast: %v: %s", err, strings.TrimSpace(string(out)))
	}
}

// write replaces the state file atomically. The file always changes (aliveAt), so
// the mod can tell a live watcher from a dead one.
func write(path string, cur *State, next State) {
	if next.Error != cur.Error && next.Error != "" {
		log.Printf("error: %s", next.Error)
	}
	b, _ := json.Marshal(next)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		log.Printf("write: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("rename: %v", err)
		return
	}
	*cur = next
}

func walSignature(db string) string {
	var parts []string
	for _, p := range []string{db, db + "-wal"} {
		if st, err := os.Stat(p); err == nil {
			parts = append(parts, fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size()))
		}
	}
	return strings.Join(parts, "|")
}

func platformUUID() (string, error) {
	out, err := exec.Command("/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return "", fmt.Errorf("ioreg: %w", err)
	}
	m := regexp.MustCompile(`"IOPlatformUUID" = "([^"]+)"`).FindSubmatch(out)
	if m == nil {
		return "", errors.New("IOPlatformUUID not found")
	}
	return string(m[1]), nil
}

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

func derive(password, salt string) []byte {
	k, err := pbkdf2.Key(sha256.New, password, []byte(salt), 100_000, 128)
	if err != nil {
		panic(err) // only on invalid parameters, which are constants here
	}
	return k
}

func hashedUUID(uuid string) string {
	a := sha1.Sum([]byte(uuid))
	b := sha256.Sum256([]byte(uuid))
	return base64.StdEncoding.EncodeToString(append(a[:], b[:]...))
}

func databaseName(userID int64, uuid string) string {
	hawawa := strings.Join([]string{".", "F", strconv.FormatInt(userID, 10), "A", "F", reverse(uuid), ".", "|"}, ".")
	return hex.EncodeToString(derive(hawawa, reverse(hashedUUID(uuid))))[28 : 28+78]
}

func secureKey(userID int64, uuid string) string {
	parts := []string{"A", hashedUUID(uuid), "|", "F", uuid[:5], "H", strconv.FormatInt(userID, 10), "|", uuid[7:]}
	salt := uuid[int(float64(len(uuid))*0.3):]
	return hex.EncodeToString(derive(reverse(strings.Join(parts, "F")), salt))
}

func loadPlists() []map[string]any {
	paths, _ := filepath.Glob(filepath.Join(container, "Preferences/com.kakao.KakaoTalkMac*.plist"))
	paths = append(paths, filepath.Join(home, "Library/Preferences/com.kakao.KakaoTalkMac.plist"))
	var out []map[string]any
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var m map[string]any
		if _, err := plist.Unmarshal(b, &m); err == nil {
			out = append(out, m)
		}
	}
	return out
}

func commonDigitSuffix(keys []string, prefix string) (int64, bool) {
	var sfx []string
	for _, k := range keys {
		if strings.HasPrefix(k, prefix) {
			sfx = append(sfx, k[len(prefix):])
		}
	}
	if len(sfx) < 2 {
		return 0, false
	}
	common := sfx[0]
	for _, s := range sfx[1:] {
		for !strings.HasSuffix(s, common) {
			common = common[1:]
		}
	}
	m := regexp.MustCompile(`\d+$`).FindString(common)
	n, err := strconv.ParseInt(m, 10, 64)
	return n, err == nil && n > 0
}

func asInt(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case uint64:
		return int64(x), true
	case float64:
		return int64(x), true
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	}
	return 0, false
}

func candidateIDs(plists []map[string]any) []int64 {
	var ids []int64
	for _, pl := range plists {
		keys := make([]string, 0, len(pl))
		for k := range pl {
			keys = append(keys, k)
		}
		for _, p := range []string{"FSChatWindowTransparency", "NSWindow Frame FSChatWindowFrame_"} {
			if n, ok := commonDigitSuffix(keys, p); ok {
				ids = append(ids, n)
			}
		}
		for _, k := range []string{"userId", "user_id", "KAKAO_USER_ID", "userID"} {
			if n, ok := asInt(pl[k]); ok && n > 0 {
				ids = append(ids, n)
			}
		}
		if list, ok := pl["AlertKakaoIDsList"].([]any); ok {
			for _, v := range list {
				if n, ok := asInt(v); ok && n > 0 {
					ids = append(ids, n)
				}
			}
		}
	}
	return ids
}

func revisionHashes(plists []map[string]any) []string {
	var out []string
	for _, pl := range plists {
		for k, v := range pl {
			h, ok := strings.CutPrefix(k, "DESIGNATEDFRIENDSREVISION:")
			if !ok || h == emptyAccountHash {
				continue
			}
			if n, ok := asInt(v); ok && n != 0 {
				out = append(out, h)
			}
		}
	}
	return out
}

func bruteSHA512(target string) (int64, bool) {
	t, err := hex.DecodeString(target)
	if err != nil || len(t) != sha512.Size {
		return 0, false
	}
	for i := int64(1); i < bruteLimit; i++ {
		if h := sha512.Sum512([]byte(strconv.FormatInt(i, 10))); bytes.Equal(h[:], t) {
			return i, true
		}
	}
	return 0, false
}

// openDB finds the DB file and its key. Returns the DB path and the hex key.
func openDB(sqlcipher string) (string, string, error) {
	if _, err := os.Stat(sqlcipher); err != nil {
		return "", "", fmt.Errorf("sqlcipher not found at %s", sqlcipher)
	}
	entries, err := os.ReadDir(dbDir)
	if err != nil {
		return "", "", fmt.Errorf("cannot list KakaoTalk DB folder (Full Disk Access?): %w", err)
	}
	names := map[string]string{}
	for _, e := range entries {
		if dbNameRe.MatchString(e.Name()) {
			names[strings.TrimSuffix(e.Name(), ".db")] = e.Name()
		}
	}
	if len(names) == 0 {
		return "", "", errors.New("no KakaoTalk DB file")
	}
	uuid, err := platformUUID()
	if err != nil {
		return "", "", err
	}
	plists := loadPlists()
	try := func(id int64) (string, string, bool) {
		if f, ok := names[databaseName(id, uuid)]; ok {
			return filepath.Join(dbDir, f), secureKey(id, uuid), true
		}
		return "", "", false
	}
	for _, id := range candidateIDs(plists) {
		if db, key, ok := try(id); ok {
			return db, key, nil
		}
	}
	for _, h := range revisionHashes(plists) {
		if id, ok := bruteSHA512(h); ok {
			if db, key, ok := try(id); ok {
				return db, key, nil
			}
		}
	}
	return "", "", errors.New("userId not found (no candidate reproduces the DB file name)")
}

// chat is the watched 1:1 chat as the last reading found it.
type chat struct {
	ID     int64
	Unread bool
	Names  []string // the person's display name, friend nickname and nickname, as the chat list may show them
}

// query reads the watched 1:1 chat: whether it has unread messages, its id and
// the names it can be listed under. The name is matched in Go; no outside text
// reaches SQL.
func query(sqlcipher, db, key, sender string) (chat, error) {
	body, err := runSQL(sqlcipher, db, key,
		"SELECT r.chatId AS c, r.countOfNewMessage AS unread, u.displayName AS d, u.friendNickName AS f, u.nickName AS n "+
			"FROM NTChatRoom r JOIN NTUser u ON r.directChatMemberUserId = u.userId AND u.linkId = 0;")
	if err != nil {
		return chat{}, err
	}
	var rows []struct {
		ChatID int64   `json:"c"`
		Unread int64   `json:"unread"`
		Dn     *string `json:"d"`
		Fn     *string `json:"f"`
		Nn     *string `json:"n"`
	}
	if err := decodeRows(body[0], &rows); err != nil {
		return chat{}, err
	}
	var found *chat
	for _, r := range rows {
		if !eq(r.Dn, sender) && !eq(r.Fn, sender) && !eq(r.Nn, sender) {
			continue
		}
		c := chat{ID: r.ChatID, Unread: r.Unread > 0, Names: names(r.Fn, r.Dn, r.Nn)}
		if found == nil || (c.Unread && !found.Unread) {
			found = &c
		}
	}
	if found == nil {
		// The name stays out of the message: it lands in the state file and the log.
		return chat{}, errors.New("no 1:1 chat with WATCH_SENDER")
	}
	return *found, nil
}

// runSQL runs statements through sqlcipher (read-only, key on stdin) and returns
// the JSON output of each statement, in order.
func runSQL(sqlcipher, db, key string, statements ...string) ([]string, error) {
	var script strings.Builder
	script.WriteString("PRAGMA cipher_default_compatibility=3;\nPRAGMA key='" + key + "';\n.mode json\n")
	for _, s := range statements {
		script.WriteString(".print " + marker + "\n" + s + "\n")
	}
	cmd := exec.Command(sqlcipher, "-readonly", "-bail", db)
	cmd.Stdin = strings.NewReader(script.String())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.ReplaceAll(strings.TrimSpace(stderr.String()), key, "<key>")
		return nil, fmt.Errorf("sqlcipher: %s", lastLine(msg, err.Error()))
	}
	parts := strings.Split(stdout.String(), marker+"\n")
	if len(parts) != len(statements)+1 {
		return nil, errors.New("sqlcipher output not understood")
	}
	return parts[1:], nil
}

func decodeRows(body string, rows any) error {
	if strings.TrimSpace(body) == "" {
		return nil // sqlcipher prints nothing for an empty result
	}
	if err := json.Unmarshal([]byte(body), rows); err != nil {
		return fmt.Errorf("sqlcipher json: %w", err)
	}
	return nil
}

func names(ps ...*string) []string {
	var out []string
	for _, p := range ps {
		if p != nil && *p != "" && !slices.Contains(out, *p) {
			out = append(out, *p)
		}
	}
	return out
}

func eq(p *string, s string) bool { return p != nil && *p == s }

func lastLine(s, fallback string) string {
	if s == "" {
		return fallback
	}
	lines := strings.Split(s, "\n")
	l := lines[len(lines)-1]
	if len(l) > 160 {
		l = l[:160]
	}
	return l
}
