package koko

// koko.go drives JumpServer's koko terminal (SSH on port 2222) as a
// programmable session, so an agent can run a command on a managed asset
// through the bastion instead of connecting to the host directly.
//
// Why a TUI driver is necessary: koko only speaks its own full-screen terminal
// UI on 2222. A ConnectionToken (authentication.models.ConnectionToken) looks
// like the natural automation handle, but koko rejects it as an SSH credential
// -- it is for the official jumpserver-client, not for OpenSSH. macOS ssh also
// has no "host:asset" syntax. So the only route is: open a PTY, type the asset
// into koko's search box, confirm, and read the resulting shell.
//
// Verified flow (node-071, 2026-10-14):
//
//	wait for TUI     -> status bar contains "Ctrl+C退出"
//	Ctrl+U, type     -> asset list filters to "1-1 / 1"
//	Enter            -> status bar gains "v详情"
//	Enter            -> "开始连接到opsuser(opsuser)@192.0.2.71", shell prompt
//	command          -> output, then prompt again
//
// Two rendering details drive the implementation: koko repaints the whole
// screen (it embeds tmux), so the useful text is the *last* frame, and a PTY
// with a zero window size never renders at all.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
	"github.com/oekit/network/sshx"

	"golang.org/x/crypto/ssh"

	"github.com/yi-nology/jumpserver-kit/pkg/jmsapi"
)

// settleGrace is how long to wait after the end marker first appears before
// starting to check whether the parsed result has actually arrived.
//
// It is an observation window, not a deadline: the loop still returns early once
// two consecutive samples agree, so a fast command costs ~0.6s instead of the
// full window. At 1500ms this dominated every call — four commands through a
// reused session measured 24.7s before the stability check existed and 31.3s
// after. 600ms keeps a margin for the pane to start painting while leaving the
// "two identical samples" guarantee (the part that actually fixes truncation)
// untouched.
const settleGrace = 600 * time.Millisecond

// Markers bracket the command output. They are echoed back through the shell,
// so the region between them can be carved out of the screen paint.
//
// markRC rides inside the piped block rather than after it: the command is piped
// into `cat -n`, so a `$?` read after the pipeline reports cat's status, which is
// always 0.
const (
	markBeginFmt = "__JMSX_BEGIN_%s__"
	markEndFmt   = "__JMSX_END_%s__"
	markRCFmt    = "__JMSX_RC_%s__"
)

const maxScreen = 4 << 20 // 4 MiB

// ptyRows/ptyCols: koko embeds tmux and repaints only what fits the window, so
// these bound how much command output survives a repaint. 50x220 was verified to
// render; much larger requests (200x2000 was tried first) stall the handshake.
const (
	ptyRows = 50
	ptyCols = 220
)

// buffer is a bounded, concurrency-safe rolling capture of the koko screen.
type buffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > maxScreen {
		b.buf = b.buf[len(b.buf)-maxScreen:]
	}
	return len(p), nil
}

// Reset drops everything captured so far. It is called just before a command is
// sent so the following bytes are exactly that command's output, instead of
// several hundred KB of pane repaints that preceded it.
func (b *buffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = b.buf[:0]
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// Koko is one authenticated koko session, pre-positioned on an asset shell.
type Koko struct {
	Client  *ssh.Client
	Session *ssh.Session
	Stdin   io.WriteCloser
	Stdout  io.Reader
	Screen  *buffer

	Asset   string
	account string
	// user is the JumpServer account the session is authorised as.
	user string

	// epoch is the base for the per-command row numbering; see lineEpochStride.
	epoch int

	// walk is how long the TUI walk took: dialing, waiting for the asset
	// panel, searching, confirming, waiting for the prompt. It is the
	// cost every session pays before any command of the caller's runs,
	// so it is measured rather than assumed.
	walk time.Duration

	// fallbackReason is why this session was opened through the terminal
	// instead of a connection token. It is empty when the terminal was
	// asked for directly.
	fallbackReason string

	// lastOutput is the remote file holding the previous command's raw output.
	// Exec tees there so a result taller than the pane can be re-read in full
	// WITHOUT running the command twice — re-running is not an option, since
	// the command may append, delete, or otherwise have side effects.
	lastOutput string
}

// Config describes how to reach the bastion.
type Config struct {
	Host    string // bastion host
	Port    int    // koko SSH port, 2222
	User    string // JumpServer user (has an SSHKey registered)
	KeyPath string // private key path

	// Host-key verification for the SSH connection to koko.
	//
	// KnownHostsPath names an OpenSSH known_hosts file; HostKeyFingerprint
	// pins one key by its SHA256 fingerprint (ssh.FingerprintSHA256, e.g.
	// "SHA256:..."). If neither is set the connection is REFUSED unless
	// InsecureHostKey is explicitly true (JMS_KOKO_INSECURE_HOST_KEY).
	KnownHostsPath     string
	HostKeyFingerprint string
	InsecureHostKey    bool

	// Backend selects how a session is opened: "auto" (the connection token
	// first, the TUI as a fallback), "token" or "tui". Empty means auto.
	Backend string

	// HandshakeTimeout bounds the SSH handshake on session open. The
	// default upstream (5s) is right for a datacentre LAN; a path through
	// a VPN/mesh can stall for longer (measured: 1 in 4 session opens on
	// a tailscale path timed out at 5s while the network healed around
	// it). Zero means the 15s default.
	HandshakeTimeout time.Duration

	// DialRetries is how many times a HANDSHAKE-CLASS session-open
	// failure is retried (default 1). Only handshake failures retry: the
	// connection never came up, so nothing was ever delivered — the
	// never-replay rule does not apply to a dial that delivered nothing.
	// An auth refusal or a channel-open error is a verdict, not a blip,
	// and is never retried.
	DialRetries int

	// BgTTL bounds how long a background job (jmsx_bg_start) may run before
	// bg_check reports it as timeout. 0 disables the timeout state — the
	// handler-side shell line omits the TIMEOUT branch entirely when this
	// is zero, so the default deployment has no timeout verdict.
	BgTTL time.Duration

	// API is the bastion's REST client. The connection-token backend needs it
	// to resolve the asset and to mint the token; the TUI path does not use
	// it at all.
	API *jmsapi.Client

	// Pool keeps the koko connections open between tool calls.
	//
	// A nil pool means every session opens its own connection, which is
	// correct and costs a handshake each time. The pool turns that into a
	// lookup.
	Pool *Pool

	// Assets resolves asset references, remembering the listing for a while.
	//
	// It is here because a fleet sweep opens one session per host and each
	// session resolves the asset it was given. Without the cache the sweep
	// fetches the whole estate once per host and spends more time listing
	// assets than running commands.
	//
	// A nil resolver is fine: the resolution then fetches the listing every
	// time, which is correct and only slow.
	Assets *jmsapi.AssetResolver

	// Delegation makes the connection-token backend mint the token as the
	// delegated user instead of as the API token's owner.
	//
	// The difference is the authority the session carries: the delegated
	// user is the account the sessions have always run as, while the API
	// token's owner is an administrator on this deployment. A nil value (or
	// one that is not fully configured) means the token is minted with the
	// API token, and the doctor says so.
	Delegation *jmsapi.DelegationConfig

	// Memory remembers which backend worked, so that a bastion where the
	// connection-token scheme is not available does not pay for finding
	// that out again on every call.
	//
	// It is a POINTER because the sessions of a sweep share it: one
	// process, one memory. A nil value means "no memory" — every call
	// then uses the default order, which is the token path first.
	Memory *BackendMemory
}

// dialWithHandshakeRetry dials within the budget, redialing handshake-timeout
// blips up to cfg.DialRetries times (default one retry). The retry LOOP lives
// in sshx.DialWithPolicy now (network#125 absorbed this shape — budget shared
// across attempts, never amplified by the redial); what stays here is the
// POLICY: only a handshake timeout retries, because the connection never came
// up — nothing was delivered, so the never-replay rule does not apply to a
// dial that delivered nothing. An auth refusal is a verdict, not a blip, and
// is never retried: the default Retryable recognises only the typed timeout
// sentinel (network#116 absorbed the judgement after the old wording matcher
// silently redialled refusals).
func dialWithHandshakeRetry(ctx context.Context, addr string, cc *ssh.ClientConfig,
	timeout time.Duration, cfg Config) (*ssh.Client, error) {
	opts := sshx.DialOptions{Budget: timeout, Handshake: handshakeTimeoutOf(cfg)}
	if redialOff(cfg) {
		// 0 = 关掉重拨：旁路 DialWithPolicy 直连。⚠️ 不能把这个值交给
		// policy —— 上游把 Retries<=0 读作「默认 1」，0 的语义会被吃掉
		//（收编审阅 verifier 发现；旧手写循环里 0 就是不重拨）。
		return sshx.Dial(ctx, addr, cc, opts)
	}
	return sshx.DialWithPolicy(ctx, addr, cc, opts, dialPolicyOf(cfg))
}

// handshakeTimeoutOf bounds the SSH handshake on session open. The upstream
// default (5s) suits a datacentre LAN; a VPN/mesh path can stall longer —
// measured 1-in-4 session opens timing out on a tailscale path at 5s.
func handshakeTimeoutOf(cfg Config) time.Duration {
	if cfg.HandshakeTimeout > 0 {
		return cfg.HandshakeTimeout
	}
	return 15 * time.Second
}

// dialPolicyOf is the retry side of the dial. Retryable stays NIL on purpose:
// the sshx default retries ONLY ErrHandshakeTimeout, so an auth refusal (a
// verdict about the credential) can never be redialled. The test pins this
// contract — do not add a Retryable here without re-reading the
// verdict-not-blip rule above.
//
// 前提：redialOff(cfg) == false —— 0/负值在 dialWithHandshakeRetry 里旁路，
// 不到这里（上游会把 <=0 提升为默认 1 次重拨）。
func dialPolicyOf(cfg Config) sshx.DialPolicy {
	return sshx.DialPolicy{Retries: cfg.DialRetries}
}

// redialOff says the config asked for NO redial (DialRetries 0 or negative).
func redialOff(cfg Config) bool {
	return cfg.DialRetries <= 0
}

func (c Config) address() string {
	// JoinHostPort keeps IPv6 literals bracketed: "%s:%d" on a host derived
	// from an IPv6 JUMPSERVER_URL would produce "::1:2222", which is not a
	// dialable address. mint.go already joins this way; the two must agree.
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// target describes where the session is going — in terms the operator can
// act on.
//
// ⚠️ The host and the user have NO defaults (a default would point one
// deployment's clients at somebody else's bastion) ⇒ an unset one has to
// say so BY NAME here. The dial error underneath would otherwise read
// "dial koko :2222 as :" — a blank that looks like a typo rather than
// "this was never configured", and sends the operator after the network
// instead of after the configuration.
func (c Config) target() string {
	host := c.Host
	if host == "" {
		host = "(JMS_BASTION_HOST is not set)"
	}
	user := c.User
	if user == "" {
		user = "(JMS_KOKO_USER is not set)"
	}
	return fmt.Sprintf("%s:%d as %s", host, c.Port, user)
}

// OpenTUI dials koko and drives its TUI onto the given asset, returning a
// session whose shell is ready for commands.
//
// It is the fallback backend. Open picks it when the connection-token path is
// unavailable or refused — see backend.go for why the choice between them is
// made before anything is executed and never after.
// validateTUISelector refuses control characters in the values typed into the
// koko PTY. A CR/LF/ESC in an asset or account name would be delivered as
// keystrokes to the interactive panel (selecting some other asset or running a
// command in the UI), so it is rejected before any dial.
func validateTUISelector(field, value string) error {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s %q contains control characters; refusing to type it into the koko terminal", field, value)
		}
	}
	return nil
}

func OpenTUI(ctx context.Context, cfg Config, asset, account string, timeout time.Duration) (*Koko, error) {
	started := time.Now()
	if strings.TrimSpace(asset) == "" {
		return nil, fmt.Errorf("asset is required: refusing to let the koko terminal connect to the first asset in its list")
	}
	if err := validateTUISelector("asset", asset); err != nil {
		return nil, err
	}
	if err := validateTUISelector("account", account); err != nil {
		return nil, err
	}
	// ⚠️ An unset host is refused BEFORE anything is dialled.
	//
	// The address would be ":2222", and Go reads an empty host as THIS
	// machine ⇒ the terminal fallback would hand the koko private key to
	// whatever listens on this box's 2222 — a machine that is not the
	// bastion. The host has no default on purpose (a default would point
	// one deployment's clients at somebody else's bastion), so an unset one
	// has to be an error rather than a localhost.
	if cfg.Host == "" {
		return nil, fmt.Errorf("the koko terminal backend needs JMS_BASTION_HOST " +
			"(the host running koko, usually the same host as JUMPSERVER_URL); it is not set")
	}
	// Host-key verification comes first: an unconfigured (or invalid)
	// host key policy must refuse before any key is loaded or dialled.
	hostKey, err := hostKeyCallback(cfg)
	if err != nil {
		return nil, err
	}
	// The key is read and parsed by the shared SSH primitive. It is the same
	// code that answers "what type is this key" -- and a wrong-type key
	// looks exactly like a permission problem, so having one place that
	// knows the difference is worth the indirection.
	signer, err := sshx.LoadSigner(cfg.KeyPath)
	if err != nil {
		return nil, err
	}

	cc := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKey,
	}

	// The connect and the handshake are bounded separately: a port that
	// accepts the connection and then never speaks SSH would otherwise
	// hang this call forever — and the fallback is already out of the
	// picture, because the fallback IS this path.
	client, err := dialWithHandshakeRetry(ctx, cfg.address(), cc, timeout, cfg)
	if err != nil {
		return nil, fmt.Errorf("dial koko %s: %w", cfg.target(), err)
	}

	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("new session: %w", err)
	}

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.ECHONL:        1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm", ptyRows, ptyCols, modes); err != nil {
		client.Close()
		return nil, fmt.Errorf("request pty: %w", err)
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := sess.Shell(); err != nil {
		client.Close()
		return nil, fmt.Errorf("shell: %w", err)
	}

	screen := &buffer{}
	// The screen is read in the background for the whole session, so a panic
	// here would be a panic with nobody watching: async turns it into a
	// logged stack instead of a dead server.
	async.GoSafeLabeled("koko-stdout", func() {
		if _, err := screen.ReadFrom(stdout); err != nil {
			logx.Error("koko stdout ended", "err", err)
		}
	})

	k := &Koko{
		Client: client, Session: sess, Stdin: stdin, Stdout: stdout,
		Screen: screen, Asset: asset, account: account, user: cfg.User,
	}

	if err := k.selectAsset(timeout); err != nil {
		k.Close()
		return nil, err
	}
	// The walk is over: the shell is ready and the caller's first command
	// can go out. Only a completed walk is a sample -- a failed one says
	// nothing about what a session costs.
	k.walk = time.Since(started)
	recordWalk(k.walk, tagTUI)
	return k, nil
}

// WalkDuration is how long the TUI walk took to reach the asset's shell.
//
// It is the price every session pays before any command runs, and the
// number a caller planning a fleet sweep needs.
func (k *Koko) WalkDuration() time.Duration { return k.walk }

// UploadChunkBytes is how much one upload command may carry.
//
// The pane bounds it: a typed line has to survive the terminal, and the pane
// is 220 columns wide.
func (k *Koko) UploadChunkBytes() int { return uploadChunkBytes }

// PutBytes is not supported on the terminal path.
//
// The TUI types into a screen, so a payload has to survive a line of text:
// the base64 path exists for that reason. The exec channel carries the bytes
// on stdin instead, which is why the token backend has no such limit.
func (k *Koko) PutBytes(remotePath string, data []byte, timeout time.Duration) error {
	return ErrChannelTransferUnsupported
}

// CanCarryBytes says whether this backend can carry file bytes on its
// command channel. The terminal path cannot.
func (k *Koko) CanCarryBytes() bool { return false }

// AppendBytes is not supported on the terminal path, for the same reason as
// PutBytes.
func (k *Koko) AppendBytes(remotePath string, data []byte, timeout time.Duration) error {
	return ErrChannelTransferUnsupported
}

// RunInput is not supported on the terminal path: a typed screen cannot
// carry a binary stream on stdin. Directory upload is honest about this
// instead of degrading to something lossy.
func (k *Koko) RunInput(command string, stdin io.Reader, timeout time.Duration) (int, error) {
	return 0, ErrChannelTransferUnsupported
}

// RunOutput: the TUI path types into a screen and cannot stream a command's
// binary stdout off it — same honesty rule as RunInput.
func (k *Koko) RunOutput(command string, stdout io.Writer, timeout time.Duration) (int, error) {
	return 0, ErrChannelTransferUnsupported
}

// PullBytes reads a byte range of a remote file through the pane.
//
// The pane is the transport, so the bytes come back in base64 chunks sized
// to fit one screen. The token path does the same job in one round trip.
func (k *Koko) PullBytes(remotePath string, start, total int64, timeout time.Duration) ([]byte, error) {
	return k.pullBytesFrom(remotePath, start, total, timeout)
}

// Describe says how this session was opened.
//
// It is what goes into the answer's `via` field, so a caller can tell a
// session that walked the terminal from one that used a connection token.
func (k *Koko) Describe() string {
	return "jumpserver koko (bastion), recorded"
}

// tuiBackendName is the short name the TUI backend reports, and the one
// backendCostTag uses to classify a command's measured cost.
const tuiBackendName = "koko TUI"

// Name is the short form of the same fact.
func (k *Koko) Name() string { return tuiBackendName }

// Identity is who the session was authorised as on the bastion side.
//
// The TUI path logs in as a JumpServer user with an SSH key, so the identity
// is that user.
func (k *Koko) Identity() string { return k.user }

// Account is the login name the session runs as.
//
// The TUI path reports the account it selected (new UI) or verified from the
// connection banner (old UI); it is empty only when nothing could name it.
func (k *Koko) Account() string { return k.account }

// Reused is always false here: the terminal path opens its own session
// every time — there is no pool behind it.
func (k *Koko) Reused() bool { return false }

// FallbackReason is why the terminal was used instead of a connection token.
//
// It is reported because a session that took the slow path is worth
// explaining: the fast path was unavailable, and the operator is the one
// who can fix that.
func (k *Koko) FallbackReason() string { return k.fallbackReason }

// promptRe matches a shell prompt such as "opsuser@node:~ $" or the bracketed
// RHEL/Kylin form "[root@k8s-10-60-226-100 ~]#".
//
// Three things about the real screen forced this shape. koko paints the pane
// inside a tmux frame, so the prompt is preceded by one or more frame bars
// rather than the start of the line. The prompt path can contain spaces
// ("~ $"), so the gap up to the "$"/"#" sigil is matched loosely but bounded.
// And the sigil is immediately followed by a frame bar, not a space, so nothing
// may be required after it -- the user@host: prefix is what keeps ordinary text
// such as "bob@example.com" from matching.
//
// The second alternative is the bracketed form, measured 2026-12-03 on the
// Kylin asset (10.60.226.100): its prompt has NO colon, so the first
// alternative -- and the whole TUI walk, which waits for a prompt -- could
// never see the shell that had in fact opened.
//
// ⚠️ The bracketed alternative is anchored to the start of a line on purpose.
// The v4 walk searches the whole capture for a prompt, and an asset COMMENT
// may contain a prompt-like string ("[root@nas ~]#"); unanchored, that would
// read as "the shell is up" before an account was ever chosen.
var promptRe = regexp.MustCompile(`(?m)[│┃║]*[\w.\-]+@[\w.\-]+:[^\n]{0,40}?[$#]|^[│┃║]*\[[\w.\-]+@[\w.\-]+[^\n]{0,40}?\][#$]`)

// koko's asset panel changed its wording between versions, and every marker
// this server depends on moved with it. Measured 2026-10-25 against the live
// bastion:
//
//	before                          now
//	------------------------------  -----------------------------------------
//	hint bar ends "Ctrl+C退出"       hint bar ends "q:退出", starts "enter:连接"
//	typing focused the search box    the box is opened with "/"
//	"清空搜索" hint                  "x:清除搜索" appears once a search is active
//	"没有匹配资产"                    "没有匹配的资产"
//	                                 "正在连接 <user>(<user>)@<address>" names the
//	                                   asset that was actually selected
//
// Waiting for the old wording burned the whole timeout on every single asset,
// which looks exactly like "the bastion is down" while the bastion is fine.
const (
	// panelHint is the asset panel's key hint bar. It is the readiness
	// signal: it is present as soon as the panel has painted.
	panelHint = "enter:连接"
	// searchOpen is the title of the asset panel's search box. It is matched
	// loosely ("搜索:" would do) because the spacing around the separator is
	// a rendering detail that has already changed once.
	searchOpen = "搜索:"
	// searchClear is the hint that appears only after a search has been
	// executed, so it is the proof that the filter was applied.
	searchClear = "x:清除搜索"
	// connecting is the banner shown while a session is being opened. It
	// names the asset and address that were actually selected, which is what
	// makes it possible to notice that the wrong asset was picked.
	connecting = "正在连接"
	// panelV5Prompt is the newer koko TUI's command prompt. (The label is the
	// KOKO UI GENERATION, not the JumpServer server version: the measured
	// 10.60.64.11 deployment is JumpServer v4 with this newer koko.) This UI
	// lands on a command menu instead of painting the asset table, so the
	// prompt is the only observable readiness signal (measured 2026-12-03).
	panelV5Prompt = "Opt>"
	// hostPromptV5 is the v5 asset table's read prompt. It is printed after
	// the rows, so seeing it means the table is complete and input is live.
	hostPromptV5 = "[Host]>"
	// v5AccountPrompt is the account table's tip line. Its presence means the
	// next input is an account ROW NUMBER, not another asset search.
	v5AccountPrompt = "的账号ID"
	// idPromptV5 is the v5 account table's read prompt, printed after its
	// rows for the same reason as hostPromptV5.
	idPromptV5 = "ID>"
)

// negative markers that abort instead of retrying.
var (
	noAccount = "没有可用的授权账号"
	noAsset   = "没有匹配的资产"
	loadAcct  = "加载账号和协议"
)

func (k *Koko) send(s string) error {
	_, err := io.WriteString(k.Stdin, s)
	return err
}

// assetCounterRe matches the row counter koko paints in the asset panel,
// for example "1-35/49": the rows currently shown and the total asset count.
//
// It is the readiness signal because the panel's hint bar is not dependable.
// Measured 2026-10-25 on this bastion: the asset table paints, the counter
// appears, and the status line keeps reading "正在加载资产…" — the "Ctrl+C"
// hint bar that older deployments show never appears at all. Waiting for it
// burned the entire timeout on every single asset and then failed, which is
// exactly the kind of failure that looks like "the bastion is down" while the
// bastion is fine.
var assetCounterRe = regexp.MustCompile(`(\d+)-(\d+)/(\d+)`)

// counterTotal returns the total asset count from the most recent counter in
// the screen, or 0 when no counter is present.
func counterTotal(s string) int {
	matches := assetCounterRe.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return 0
	}
	last := matches[len(matches)-1]
	n, err := strconv.Atoi(last[3])
	if err != nil {
		return 0
	}
	return n
}

// waitForPanel waits until a koko landing page has painted.
//
// Three signals are accepted because the landing page differs across koko
// versions: the row counter ("1-34/49") and the key hint bar ("enter:连接")
// on the asset panel, and the "Opt>" command prompt on the v5 generation
// (measured 2026-12-03 on 10.60.64.11). The bool says which generation was
// found, so the walk can pick the matching input protocol.
func (k *Koko) waitForPanel(timeout time.Duration) (string, bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		s := stripANSI(lastFrame(k.Screen.String()))
		if isV5Panel(s) {
			return s, true, nil
		}
		if counterTotal(s) > 0 || strings.Contains(s, panelHint) {
			return s, false, nil
		}
		if time.Now().After(deadline) {
			return s, false, fmt.Errorf("timeout %s waiting for the asset panel to paint; screen tail: %s",
				timeout, tail(s, 400))
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// isV5Panel reports whether the screen is the v5 generation's landing page.
func isV5Panel(screen string) bool {
	for _, line := range strings.Split(screen, "\n") {
		// tmux frame bars may precede the prompt.
		if strings.HasPrefix(strings.TrimLeft(strings.TrimSpace(line), "│┃║ \t"), panelV5Prompt) {
			return true
		}
	}
	return false
}

// lastFrame returns the part of the RAW screen after the last full-screen
// clear. koko repaints the whole screen between steps (ESC[H ESC[2J), so the
// tail is the frame the user is looking at; parsing the whole capture would
// mix rows from every earlier table.
func lastFrame(raw string) string {
	const clear = "\x1b[2J"
	if i := strings.LastIndex(raw, clear); i >= 0 {
		return raw[i+len(clear):]
	}
	return raw
}

// v5AssetRow finds the row for ref in the v5 asset table. Exact matches (case
// insensitive, on the name or the address) win; when there is none, a unique
// substring match is accepted -- the tool's asset field allows a partial name,
// and the v4 walk has always searched by substring.
//
// matches reports how many DISTINCT rows qualified, so an ambiguous reference
// is refused instead of silently picking one, and a row repainted twice does
// not look like two candidates. exact says the single row matched by name or
// address in full, which is what makes a single match trustworthy even when
// the table is paginated.
//
// Rows look like "  1  | k3s-arm-43 | 10.60.226.43 | Kylin_Linux | ...". The
// column-count floor is what keeps the account table (three columns) from
// being read as an asset table.
func v5AssetRow(frame, ref string) (id int, address string, matches int, exact bool) {
	low := strings.ToLower(strings.TrimSpace(ref))
	if low == "" {
		return 0, "", 0, false
	}
	type row struct {
		id   int
		addr string
	}
	var exactRows, looseRows []row
	seen := map[string]bool{}
	add := func(list *[]row, n int, name, addr string) {
		key := strconv.Itoa(n) + "|" + name + "|" + addr
		if seen[key] {
			return
		}
		seen[key] = true
		*list = append(*list, row{n, addr})
	}
	for _, line := range strings.Split(frame, "\n") {
		cols := strings.Split(line, "|")
		if len(cols) < 4 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(cols[0]))
		if err != nil || n <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(cols[1]))
		addr := strings.TrimSpace(cols[2])
		addrLow := strings.ToLower(addr)
		switch {
		case name == low || addrLow == low:
			add(&exactRows, n, name, addr)
		case strings.Contains(name, low) || strings.Contains(addrLow, low):
			add(&looseRows, n, name, addr)
		}
	}
	switch {
	case len(exactRows) == 1:
		return exactRows[0].id, exactRows[0].addr, 1, true
	case len(exactRows) == 0 && len(looseRows) == 1:
		return looseRows[0].id, looseRows[0].addr, 1, false
	default:
		return 0, "", len(exactRows) + len(looseRows), false
	}
}

// v5TableTotal reads the "总数量：N" footer of the v5 asset table. It is what
// says whether a partial match is unique across PAGES, not just this page.
func v5TableTotal(frame string) int {
	m := v5TotalRe.FindStringSubmatch(frame)
	if len(m) != 2 {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

var v5TotalRe = regexp.MustCompile(`总数量：(\d+)`)

// v5AccountRow is one row of the v5 account table.
type v5AccountRow struct {
	id       int
	name     string
	username string
}

// v5AccountRows parses the v5 account table. Dynamic "@INPUT" rows are
// skipped: koko would ask for a username at the next prompt and the walk has
// nobody to answer it. A row repainted twice is collapsed by its id.
func v5AccountRows(frame string) []v5AccountRow {
	// Start after the ACCOUNT table's header. The asset table shares the
	// frame, and its header says "地址"/"平台", not "用户名" — the header is
	// what keeps the two tables apart even if a future koko adds a column.
	lines := strings.Split(frame, "\n")
	start := -1
	for i, line := range lines {
		// The first ACCOUNT header is the one with a leading ID column; a
		// display name containing "用户名" must not move the start.
		if strings.Contains(line, "ID") && strings.Contains(line, "用户名") {
			start = i
			break
		}
	}
	if start < 0 {
		for i, line := range lines {
			if strings.Contains(line, "用户名") {
				start = i
				break
			}
		}
	}
	if start < 0 {
		// Header wording changed: fall back to the old shape (rows of exactly
		// three columns). The asset table has more, so it stays out.
		return v5AccountRowsOld(lines)
	}
	var out []v5AccountRow
	seen := map[int]bool{}
	for _, line := range lines[start+1:] {
		cols := strings.Split(line, "|")
		if len(cols) < 3 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(cols[0]))
		if err != nil || n <= 0 || seen[n] {
			continue
		}
		name := strings.TrimSpace(cols[1])
		username := strings.TrimSpace(cols[2])
		// Every dynamic account (@INPUT/@USER/@ANON) asks for a login name
		// at connect time; the walk has no one to answer it.
		if strings.HasPrefix(username, "@") {
			continue
		}
		seen[n] = true
		out = append(out, v5AccountRow{id: n, name: name, username: username})
	}
	return out
}

// chooseV5AccountRow picks the row to send. A named account must match the
// row's display name or username case-insensitively. An unnamed choice is
// only made when the table holds exactly one concrete account: with several,
// koko would otherwise pick one silently and the caller would not know which
// account the command ran as.
func chooseV5AccountRow(rows []v5AccountRow, want string) (v5AccountRow, error) {
	want = strings.TrimSpace(want)
	if strings.HasPrefix(want, "@") {
		return v5AccountRow{}, fmt.Errorf("account %q is dynamic: its login name is chosen "+
			"at connect time, and the TUI has no one to supply it", want)
	}
	if want != "" {
		// The username wins over a display name, as in the token path: a
		// display name may coincide with another account's username.
		hits := matchV5Rows(rows, want, func(r v5AccountRow) string { return r.username })
		if len(hits) == 0 {
			hits = matchV5Rows(rows, want, func(r v5AccountRow) string { return r.name })
		}
		switch len(hits) {
		case 1:
			return hits[0], nil
		case 0:
			return v5AccountRow{}, fmt.Errorf("no account %q on the asset (have: %s)",
				want, v5AccountNames(rows))
		default:
			return v5AccountRow{}, fmt.Errorf("account %q matches %d rows; use the username",
				want, len(hits))
		}
	}
	switch len(rows) {
	case 0:
		return v5AccountRow{}, fmt.Errorf("the asset has no static account the TUI can choose " +
			"(only dynamic @INPUT rows); pass account=<username> or use the connection-token path")
	case 1:
		return rows[0], nil
	default:
		return v5AccountRow{}, fmt.Errorf("the asset has %d accounts (%s); pass account=<username> "+
			"to choose one", len(rows), v5AccountNames(rows))
	}
}

func matchV5Rows(rows []v5AccountRow, want string,
	field func(v5AccountRow) string) []v5AccountRow {
	var hits []v5AccountRow
	for _, r := range rows {
		if strings.EqualFold(strings.TrimSpace(field(r)), want) {
			hits = append(hits, r)
		}
	}
	return hits
}

// v5AccountNames lists the usernames for a refusal, in table order (koko
// already sorts them, so the message is stable).
// v5AccountRowsOld is the header-less fallback: rows of exactly three
// columns, which is what the measured UI used before the header-based parse.
func v5AccountRowsOld(lines []string) []v5AccountRow {
	var out []v5AccountRow
	seen := map[int]bool{}
	for _, line := range lines {
		cols := strings.Split(line, "|")
		if len(cols) != 3 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(cols[0]))
		if err != nil || n <= 0 || seen[n] {
			continue
		}
		name := strings.TrimSpace(cols[1])
		username := strings.TrimSpace(cols[2])
		if strings.HasPrefix(username, "@") {
			continue
		}
		seen[n] = true
		out = append(out, v5AccountRow{id: n, name: name, username: username})
	}
	return out
}

func v5AccountNames(rows []v5AccountRow) string {
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, r.username)
	}
	return strings.Join(names, ", ")
}

// openSearchBox opens koko's asset search box.
//
// The box is opened with "/", and the panel can still be swallowing input for
// a moment after it paints, so the keystroke is sent with a settle delay and
// retried a few times. The marker is the box title, matched loosely: the
// exact spacing around the separator is a rendering detail, not a contract.
func (k *Koko) openSearchBox(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	// The panel needs a moment before it takes input.
	time.Sleep(1200 * time.Millisecond)
	for attempt := 1; attempt <= 4; attempt++ {
		if err := k.send("/"); err != nil {
			return err
		}
		if err := k.waitForText(6*time.Second, searchOpen); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(800 * time.Millisecond)
	}
	s := stripANSI(k.Screen.String())
	return fmt.Errorf("the koko search box did not open after 4 attempts; screen tail: %s", tail(s, 400))
}

// waitForText waits until the given text shows up on the screen.
func (k *Koko) waitForText(timeout time.Duration, want string) error {
	deadline := time.Now().Add(timeout)
	for {
		s := stripANSI(k.Screen.String())
		if strings.Contains(s, want) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout %s waiting for %q; screen tail: %s",
				timeout, want, tail(s, 400))
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// resolveConnectedAccount checks the account the connection banner names
// against the caller's request and returns the login name to report. want may
// be a username or a display name; the banner carries both. An empty want
// accepts whatever koko opened (the answer then names it); a named want must
// match, or the session is refused rather than reported as the requested one.
func resolveConnectedAccount(want, name, username string) (string, error) {
	if username == "" {
		if want != "" {
			return "", fmt.Errorf("koko did not name the account it connected as; "+
				"cannot verify the requested account %q", want)
		}
		return "", nil
	}
	if want != "" && !strings.EqualFold(want, name) && !strings.EqualFold(want, username) {
		return "", fmt.Errorf("koko connected as %q, not the requested account %q",
			username, want)
	}
	return username, nil
}

func (k *Koko) selectAsset(timeout time.Duration) error {
	if err := validateTUISelector("asset", k.Asset); err != nil {
		return err
	}
	// 1. Wait for a landing page to render. v5 lands on a command menu and
	// takes a different input protocol, so the generation decides the walk.
	screen, v5, err := k.waitForPanel(timeout)
	if err != nil {
		return fmt.Errorf("koko TUI did not start: %w", err)
	}
	if v5 {
		return k.selectAssetV5(timeout)
	}
	beforeTotal := counterTotal(screen)

	// 2. Open the search box and type the keyword.
	//
	// The box is opened with "/" -- typing straight into the panel does
	// nothing, because the panel rather than the box has focus until "/" is
	// pressed. On the version this was written against, Ctrl+U happened to
	// focus the box as a side effect; it no longer does.
	//
	// The panel also paints before it is ready to take input, so the first "/"
	// can be swallowed entirely. It is sent with a settle delay and retried:
	// a lost keystroke here used to cost the whole timeout and then report a
	// timeout that looked like the bastion being down.
	if err := k.openSearchBox(timeout); err != nil {
		return err
	}
	if err := k.send(k.Asset); err != nil {
		return err
	}
	// The keyword has to be visible in the box before the search is run;
	// otherwise the Enter would execute an empty search and the next Enter
	// would select the first asset in the list.
	if err := k.waitForText(timeout, "搜索:"+k.Asset); err != nil {
		return fmt.Errorf("the keyword %q never reached the koko search box: %w", k.Asset, err)
	}

	// 3. Run the search.
	if err := k.send("\r"); err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		s := stripANSI(k.Screen.String())
		if strings.Contains(s, noAsset) {
			return fmt.Errorf("koko cannot see any asset matching %q: check the name, "+
				"and that the koko user has an asset permission covering it", k.Asset)
		}
		if strings.Contains(s, searchClear) {
			break
		}
		if total := counterTotal(s); beforeTotal > 0 && total > 0 && total < beforeTotal {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("search for %q never took effect in koko; screen tail: %s",
				k.Asset, tail(s, 400))
		}
		time.Sleep(200 * time.Millisecond)
	}

	// 4. Confirm until a shell prompt appears. The first Enter selects the
	// filtered row, the next accepts the authorized account and opens the
	// session; a third may be needed if the account list is longer than one.
	// A shell prompt is the only success signal.
	//
	// Only the bytes captured from here on count as that signal: the asset
	// table above (and any comment in it) is out of scope.
	mark := len(k.Screen.String())
	var last string
	for attempt := 1; attempt <= 6; attempt++ {
		if err := k.send("\r"); err != nil {
			return err
		}
		time.Sleep(2500 * time.Millisecond)

		last = stripANSI(k.Screen.String())
		raw := k.Screen.String()
		if mark < 0 || mark > len(raw) {
			mark = 0
		}
		tail := stripANSI(raw[mark:])
		if shellPromptInTail(tail) {
			// The banner names the asset that was actually connected to.
			// If it is not the one that was asked for, the search matched
			// something else and the caller must not be told it succeeded.
			if !strings.Contains(last, k.Asset) {
				return fmt.Errorf("koko connected to a different asset than %q (screen says %q); "+
					"the search matched the wrong row", k.Asset, connectedAsset(last))
			}
			// The older UI cannot select an account; it accepts koko's first
			// one. The banner is the only place that says which one was used,
			// so a named request is verified (and refused on mismatch), and an
			// unnamed one is reported rather than left to guesswork.
			name, username := connectedAccount(tail)
			acct, err := resolveConnectedAccount(k.account, name, username)
			if err != nil {
				return err
			}
			// The banner is the authority: report the LOGIN name even when
			// the caller named the display name.
			k.account = acct
			return nil
		}
		if strings.Contains(last, noAccount) {
			return fmt.Errorf("no authorized account or terminal protocol for %q: "+
				"the asset permission needs accounts=[\"@ALL\"] (an empty accounts "+
				"list means NO accounts), and the asset needs an ssh protocol", k.Asset)
		}
		if strings.Contains(last, noAsset) {
			return fmt.Errorf("koko cannot see any asset matching %q: check the name, "+
				"and that the koko user has an asset permission covering it", k.Asset)
		}
	}
	return fmt.Errorf("no shell prompt on %q after 6 confirms; screen tail: %s",
		k.Asset, tail(last, 500))
}

// selectAssetV5 walks the v5 TUI. Its landing page is a command menu, the
// search runs by typing at it, and both the host and the account are chosen
// by their ROW NUMBER (a bare Enter only repaints the list).
//
// Measured 2026-12-03 on 10.60.64.11 (koko v5):
//
//	Opt> /k3s-arm-43 ⏎   ->  asset table, "Host>"
//	Host> 1 ⏎            ->  account table, "ID>"
//	ID> 1 ⏎              ->  "开始连接到 root(...)@<address>", shell prompt
func (k *Koko) selectAssetV5(timeout time.Duration) error {
	assetID, address, err := k.searchV5Asset(timeout)
	if err != nil {
		return err
	}
	if address == "" {
		return fmt.Errorf("the v5 asset table carried no address for %q; cannot verify the connection", k.Asset)
	}
	if err := k.send(fmt.Sprintf("%d\r", assetID)); err != nil {
		return err
	}
	// Everything painted from here on is the account step and the
	// connection. An earlier asset-table COMMENT must not be mistaken for
	// either, so the rest of the walk only looks at these bytes.
	mark := len(k.Screen.String())
	if err := k.chooseV5Account(timeout, address, mark); err != nil {
		return err
	}
	return k.waitForV5Shell(timeout, address, mark)
}

// v5Frame is the RAW screen reduced to the current frame and stripped of
// escape sequences, which is what the table parsers expect.
func (k *Koko) v5Frame() string { return k.v5FrameFrom(0) }

// v5FrameFrom is v5Frame over the bytes captured after mark. Callers set the
// mark once the caller has chosen the asset, so the asset table (and any
// comment in it) is out of scope.
func (k *Koko) v5FrameFrom(mark int) string {
	raw := k.Screen.String()
	if mark < 0 || mark > len(raw) {
		mark = 0
	}
	return stripANSI(lastFrame(raw[mark:]))
}

// screenHasPrompt reports whether the prompt is at the end of a screen line.
// koko's tmux pane wraps a prompt one character per line when the window is
// narrow (the captured fixture was taken at 80 columns), so the whitespace-
// free tail is checked too. Only the last few lines are considered: the
// prompt is the last thing painted, and joining a whole 4 MiB frame could
// synthesise a prompt out of unrelated text.
func screenHasPrompt(screen, want string) bool {
	lines := strings.Split(screen, "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	for _, line := range lines {
		if strings.HasSuffix(strings.TrimSpace(line), want) {
			return true
		}
	}
	return strings.HasSuffix(strings.Join(strings.Fields(strings.Join(lines, "\n")), ""), want)
}

// landingEchoes reports whether the landing prompt's own line already shows
// the search text (the Enter was swallowed). It looks at the "Opt>" line only,
// so a menu word that happens to contain the asset name does not count.
func landingEchoes(frame, asset string) bool {
	for _, line := range strings.Split(frame, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, panelV5Prompt) && strings.Contains(t, asset) {
			return true
		}
	}
	return false
}

// searchV5Asset types the search at the landing prompt and reads the row it
// produced. "/" marks the input as a search rather than a menu command; the
// landing page can swallow the first keystroke, so it is retried -- but only
// while the landing page is still what is on screen. Once a table or a shell
// painted, the keystrokes went somewhere, and typing the search line again
// would land in that prompt instead.
func (k *Koko) searchV5Asset(timeout time.Duration) (int, string, error) {
	if err := validateTUISelector("asset", k.Asset); err != nil {
		return 0, "", err
	}
	time.Sleep(1200 * time.Millisecond)
	deadline := time.Now().Add(timeout)
	var frame string
	for attempt := 1; attempt <= 3; attempt++ {
		if time.Now().After(deadline) {
			break
		}
		frame = k.v5Frame()
		if attempt > 1 && !strings.Contains(frame, panelV5Prompt) {
			break
		}
		// If the text is already on the landing prompt's input line (the
		// Enter was swallowed), submit it instead of appending a second copy.
		if attempt > 1 && landingEchoes(frame, k.Asset) {
			if err := k.send("\r"); err != nil {
				return 0, "", err
			}
		} else if err := k.send("/" + k.Asset + "\r"); err != nil {
			return 0, "", err
		}
		window := time.Now().Add(6 * time.Second)
		for time.Now().Before(window) && time.Now().Before(deadline) {
			frame = k.v5Frame()
			if strings.Contains(frame, noAsset) {
				return 0, "", fmt.Errorf("koko cannot see any asset matching %q: check the name, "+
					"and that the koko user has an asset permission covering it", k.Asset)
			}
			// The read prompt is printed after the rows: only then is the
			// table complete and a row number meaningful.
			if screenHasPrompt(frame, hostPromptV5) {
				id, addr, matches, exact := v5AssetRow(frame, k.Asset)
				if matches == 1 {
					if exact {
						return id, addr, nil
					}
					switch total := v5TableTotal(frame); {
					case total == 1:
						return id, addr, nil
					case total <= 0:
						return 0, "", fmt.Errorf("%q is only a partial match and the table's "+
							"total is unreadable; use the full name or the address", k.Asset)
					default:
						return 0, "", fmt.Errorf("%q is only a partial match and the search "+
							"found %d assets; be more specific", k.Asset, total)
					}
				}
				if matches > 1 {
					return 0, "", fmt.Errorf("%q matches %d assets in the v5 table; "+
						"be more specific", k.Asset, matches)
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	return 0, "", fmt.Errorf("the v5 asset table never showed %q; screen tail: %s",
		k.Asset, tail(frame, 400))
}

// chooseV5Account answers the account prompt. With one permitted account koko
// connects straight away (no table); with several it waits for a row number.
// address is the asset row's address, used to recognise the connect banner.
func (k *Koko) chooseV5Account(timeout time.Duration, address string, mark int) error {
	deadline := time.Now().Add(timeout)
	var frame string
	for {
		frame = k.v5FrameFrom(mark)
		if strings.Contains(frame, noAccount) {
			return fmt.Errorf("no authorized account or terminal protocol for %q: "+
				"the asset permission needs accounts=[\"@ALL\"] (an empty accounts "+
				"list means NO accounts), and the asset needs an ssh protocol", k.Asset)
		}
		// The read prompt is printed after the rows; the tip line alone is a
		// static label and proves nothing about the table being complete.
		if strings.Contains(frame, v5AccountPrompt) && screenHasPrompt(frame, idPromptV5) {
			row, err := chooseV5AccountRow(v5AccountRows(frame), k.account)
			if err != nil {
				return err
			}
			// The answer names the account actually used, not the one the
			// caller asked for.
			k.account = row.username
			return k.send(fmt.Sprintf("%d\r", row.id))
		}
		// One permitted account connects straight away, without a table.
		if shellPromptInTail(frame) && k.v5ConnectLineFrom(mark, address) != "" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the v5 account step never appeared; screen tail: %s", tail(frame, 400))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// waitForV5Shell waits for the asset's prompt and checks the line that names
// the opened address ("<account>(<username>)@<address>"). That line is
// scanned across the whole capture: it is painted once, and later repaints
// may have scrolled it away. The check keys on the address rather than the
// banner's wording -- the wording has changed before, the address is what
// identifies the asset.
func (k *Koko) waitForV5Shell(timeout time.Duration, address string, mark int) error {
	if address == "" {
		return fmt.Errorf("the asset table carried no address; cannot verify which asset was opened")
	}
	deadline := time.Now().Add(timeout)
	var frame string
	for {
		frame = k.v5FrameFrom(mark)
		if strings.Contains(frame, noAccount) {
			return fmt.Errorf("no authorized account or terminal protocol for %q", k.Asset)
		}
		if shellPromptInTail(frame) {
			line := k.v5ConnectLineFrom(mark, address)
			if line != "" {
				// The connect line names "<name>(<username>)@<address>". The
				// answer reports the login name; a named request is verified.
				name, username := connectedAccount(line)
				acct, err := resolveConnectedAccount(k.account, name, username)
				if err != nil {
					return err
				}
				if acct == "" {
					return fmt.Errorf("the shell is up on %q but koko did not name the "+
						"account it connected as", k.Asset)
				}
				// The banner is the authority: report the LOGIN name even
				// when the caller named the display name.
				k.account = acct
				return nil
			}
			// A prompt-like line inside a table comment is not evidence.
			// But a REAL banner naming a different address is: fail fast
			// instead of waiting out the timeout for the right one.
			raw := k.Screen.String()
			if mark < 0 || mark > len(raw) {
				mark = 0
			}
			if name, user := connectedAccount(stripANSI(raw[mark:])); user != "" {
				return fmt.Errorf("koko connected as %s(%s) but not to %s; the search "+
					"matched the wrong row", name, user, address)
			}
			// No banner at all yet: keep waiting for the connect line.
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no shell prompt on %q after the account choice; screen tail: %s",
				k.Asset, tail(frame, 500))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// v5ConnectLine returns the line naming the opened address as
// "<account>(<username>)@<address>". It keys on "@<address>" with a right
// boundary -- "@10.60.226.4" must not match "@10.60.226.43" -- and prefers a
// line that also names the requested account, so a stray comment cannot win
// over the connect banner. A prompt that literally contains the address is
// acceptable evidence too, but only if it names the account as well.
func (k *Koko) v5ConnectLine(address string) string {
	return k.v5ConnectLineIn(k.Screen.String(), address)
}

// v5ConnectLineFrom is v5ConnectLine over the bytes captured after mark, so a
// pre-selection table comment cannot be taken for the connection.
func (k *Koko) v5ConnectLineFrom(mark int, address string) string {
	raw := k.Screen.String()
	if mark < 0 || mark > len(raw) {
		mark = 0
	}
	return k.v5ConnectLineIn(raw[mark:], address)
}

func (k *Koko) v5ConnectLineIn(raw, address string) string {
	if address == "" {
		return ""
	}
	needle := "@" + strings.ToLower(address)
	acct := strings.ToLower(strings.TrimSpace(k.account))
	lines := strings.Split(stripANSI(raw), "\n")
	var fallback string
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		// Skip table rows, but not a banner glued after one.
		if isTableRow(line) && !strings.Contains(line, connecting) &&
			!strings.Contains(line, "开始连接到") {
			continue
		}
		low := strings.ToLower(line)
		idx := strings.Index(low, needle)
		if idx < 0 {
			continue
		}
		end := idx + len(needle)
		if end < len(low) && isHostChar(low[end]) {
			continue
		}
		line = strings.TrimSpace(line)
		if acct == "" {
			return line
		}
		if strings.Contains(low, acct+"(") || strings.Contains(low, "("+acct+")") {
			return line
		}
		if fallback == "" {
			fallback = line
		}
	}
	return fallback
}

// isHostChar says whether b can be part of a host name or address, which is
// what gives the @<address> match its right boundary.
func isHostChar(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' ||
		b >= 'A' && b <= 'Z' || b == '.' || b == '-'
}

// Exec runs one command on the asset and returns its combined output plus the
// exit code parsed from the trailing marker.
//
// The command is piped through `cat -n` on purpose. koko's tmux pane packs
// short lines side by side, so without line numbers a two-line result arrives as
// one scrambled row and the original ordering is unrecoverable. The numbers give
// parseOutput a key to reassemble the rows.
// spaceMark stands in for every space in the command output while it crosses the
// terminal.
//
// koko renders the asset session through tmux, and tmux treats spaces in the
// pane as column padding and swallows them: `echo hello world` arrives as
// `helloworld`, and `ls -la` loses every column separator. Spaces in koko's own
// chrome survive, so this is specific to the pane.
//
// ASCII 0x1E (record separator) is used because it cannot occur in ordinary
// output, unlike a printable stand-in such as '~', which would corrupt any path
// containing a tilde.
const spaceMark = "\x1e"

// spaceMarkEscape is how spaceMark is spelled on the *sending* side. The raw
// 0x1E byte must not be embedded in the command line: it is a control character
// that the shell will not pass through cleanly. tr's octal escape does the job,
// and must agree with spaceMark for the parser to recognise it.
const spaceMarkEscape = `\036`

// lineEpochStride is added to the row counter before every command.
//
// `cat -n` restarts at 1 for each invocation, so on a shared shell a repaint of
// the previous command's rows is indistinguishable from this one's -- four
// different commands came back as four copies of the first answer. Prefixing
// every row with a counter that only moves forward makes the numbering unique
// for the life of the session, so old scrollback sorts below the current
// command instead of colliding with it.
const lineEpochStride = 1000

func (k *Koko) Exec(command string, timeout time.Duration) (string, int, bool, error) {
	return k.exec(command, timeout, true)
}

// exec is Exec with control over the tee artefact.
//
// `capture` must be false for this tool's own bookkeeping commands (measuring a
// file, pulling a chunk back). Those go through the same pane, so tee'ing them
// would overwrite lastOutput with the bookkeeping command's own output — and a
// subsequent full read would then return the size of the file instead of the
// file. Only the caller's command is worth keeping.
// newCapturePath returns an unpredictable capture file name: 128 bits from
// crypto/rand. The old name (/tmp/.jmsx-out-<epoch>-<pid>) was guessable and
// world-readable (default umask): a local user could pre-create a symlink and
// make tee overwrite another file, or read the command output.
func newCapturePath() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "/tmp/.jmsx-out-" + hex.EncodeToString(b[:]), nil
}

func (k *Koko) exec(command string, timeout time.Duration, capture bool) (string, int, bool, error) {
	m := newMarks()
	k.epoch += lineEpochStride
	epoch := k.epoch

	// Drop the previous artefact only when this run is replacing it. Without
	// this a reused session accumulates one capture file per command and only
	// the newest is ever cleaned up. It must NOT happen for capture=false: those
	// runs are the tool measuring or pulling lastOutput, and deleting it there
	// means measuring an already-unlinked file and reading zero bytes.
	rawFile := ""
	if capture {
		if k.lastOutput != "" {
			_ = k.send(fmt.Sprintf("rm -f %s\n", k.lastOutput))
		}
		// Tee the raw stream to a file before the numbering pipeline mangles it.
		// That file is the only place the complete result survives, because the
		// pane only ever shows the last ~40 rows; `full=true` reads it back in
		// chunks. Re-running the command instead is not an option: it may append,
		// delete or otherwise have side effects, so the answer has to come from
		// this run.
		var pathErr error
		rawFile, pathErr = newCapturePath()
		if pathErr != nil {
			return "", -1, false, notSent(fmt.Errorf("create capture path: %w", pathErr))
		}
		k.lastOutput = rawFile
	}

	tee := ""
	if rawFile != "" {
		// umask 077 makes tee create the capture 0600 (the default umask
		// left command output world-readable on shared hosts).
		tee = "(umask 077; tee " + rawFile + ") | "
	}
	wrapped := fmt.Sprintf(
		"{ echo %s; %s; echo \"%s\"$?; } 2>&1 | "+tee+"cat -n | "+
			"sed 's/^ *\\([0-9][0-9]*\\)/%d-\\1/' | tr '\\t ' '@%s'; echo %s\n",
		m.begin, command, m.rc, epoch, spaceMarkEscape, m.end)

	// Start from an empty capture: everything before this point is pane
	// repaint noise from navigating the TUI, and searching it for the marker
	// both wastes memory and risks matching a stale one.
	k.Screen.Reset()
	before := 0

	if err := k.send(wrapped); err != nil {
		// The command never reached the terminal, so it never reached the
		// machine: running it again is safe.
		return "", -1, false, notSent(fmt.Errorf("send command: %w", err))
	}

	deadline := time.Now().Add(timeout)
	settle := time.Time{}  // when this command's end marker first showed up
	lastRows := -1         // row count on the previous poll
	lastCode := -1         // exit code seen on the previous poll
	lastPaint := uint64(0) // fingerprint of the rows' text
	stable := 0            // consecutive polls that agreed on both
	var screen string
	for {
		cur := k.Screen.String()

		// The deadline is checked unconditionally: koko can repaint forever
		// after the marker appears, and a check inside one branch only would
		// spin indefinitely in the other.
		if time.Now().After(deadline) {
			fresh := stripANSI(cur[min(before, len(cur)):])
			// The command WAS typed into the shell, so it may well be
			// running on the machine right now. It is never replayed.
			//
			// ⚠️ The wording has to say so: the agent reads this text and
			// decides what to do next, and a failure that does not say
			// "it may still be running" is one the agent retries — which
			// is how `rm -rf` runs twice. The token path says it; this
			// path must say it too.
			return "", -1, false, maybeSent(fmt.Errorf(
				"the command may already be running on the machine: it did not finish within %s. "+
					"If it ends the shell (a bare 'exit'), "+
					"the end marker never appears -- wrap it in a subshell, e.g. sh -c 'exit 42'. "+
					"Partial screen: %s",
				timeout, tail(fresh, 400)))
		}

		// Only look at bytes produced by THIS command, and only at a *real*
		// marker rather than the terminal's echo of what we typed.
		//
		// The PTY echoes the command line itself, and that line contains the
		// literal text `echo __JMSX_END_...`, so a plain substring test fires
		// the instant the command is sent -- before it has run.
		fresh := cur[min(before, len(cur)):]
		if !strings.Contains(fresh, m.end) {
			settle = time.Time{}
			lastRows, lastCode, lastPaint = -1, -1, 0
			time.Sleep(200 * time.Millisecond)
			continue
		}

		// koko keeps repainting after the last byte arrives, and parsing
		// mid-repaint yields a half-painted row.
		if settle.IsZero() {
			settle = time.Now()
		}

		// Wait for the capture to STOP GROWING, not merely to be non-empty.
		//
		// The end marker is emitted outside the pipe, so it can appear while the
		// numbered payload is still being painted; and a wide payload reaches
		// the screen slower than a narrow one. Accepting the first non-empty
		// parse is what made a 3292-byte transfer come back as 1645 bytes —
		// every chunk short by roughly half, with nothing in the result to say
		// so. Two consecutive identical signatures is the cheapest evidence that
		// painting has caught up.
		//
		// The signature includes the exit code because a command with no output
		// at all (`false`) has zero rows forever; waiting on rows alone would
		// hang it until the deadline instead of returning exit_code 1.
		if time.Since(settle) >= settleGrace {
			n, code, paint := resultSignature(cur, m, epoch)
			if (n > 0 || code >= 0) && n == lastRows && code == lastCode && paint == lastPaint {
				stable++
				if stable >= 2 {
					screen = cur
					break
				}
			} else {
				stable = 0
			}
			lastRows, lastCode, lastPaint = n, code, paint
		}
		time.Sleep(250 * time.Millisecond)
	}

	body := screen[min(before, len(screen)):]
	// The RAW body, not the stripped one: the row matcher needs the escape
	// sequences to know where a row starts (see lastNumberedStart).
	out, code, truncated, err := parseOutput(body, m, epoch)
	if err != nil {
		// ⚠️ NOT classified, on purpose. The end marker WAS on the
		// screen (the loop only breaks once it is there and the paint
		// has settled), so the command ran to completion — only the
		// OUTPUT could not be read back. Calling that "maybe sent" would
		// put a finished command into the "may still be running"
		// collection, and that collection has to be trustworthy: it is
		// what stops somebody from replaying a command.
		//
		// "Nobody said" is the honest answer here.
		return out, code, truncated, err
	}
	return out, code, truncated, nil
}

// PullCommandOutput reads back the complete output of the last Exec, from the
// file Exec tee'd on that run.
//
// The pane keeps ~40 rows, so anything taller is simply gone from the screen.
// Re-running the command to recover it would be wrong for any command with side
// effects, so this reads the artefact of the run that already happened.
func (k *Koko) PullCommandOutput(command string, timeout time.Duration) (string, error) {
	if k.lastOutput == "" {
		return "", fmt.Errorf("no output was captured for a re-read; run the command first")
	}
	sizeOut, _, _, err := k.exec(fmt.Sprintf("wc -c < %s | tr -d ' '", k.lastOutput), timeout, false)
	if err != nil {
		return "", fmt.Errorf("measure captured output: %w", err)
	}
	var size int64
	fmt.Sscanf(strings.TrimSpace(sizeOut), "%d", &size)
	if size <= 0 {
		return "", fmt.Errorf("the captured output is empty (no tee artefact for %s)", command)
	}

	raw, err := k.pullBytes(k.lastOutput, size, timeout)
	if err != nil {
		return "", err
	}
	if int64(len(raw)) != size {
		// The pane could not hold the whole capture even after the chunker
		// shrank. Say how much is missing rather than returning a short answer
		// that reads as complete.
		return "", fmt.Errorf("recovered %d of %d bytes of the captured output; "+
			"re-run with a command that produces less (pipe through head/tail) "+
			"or narrow it with a filter", len(raw), size)
	}
	// The tee captures the pre-numbering stream, which still contains the begin
	// and rc markers this tool synthesised. They are scaffolding, not output.
	return stripScaffolding(string(raw), command), nil
}

func (k *Koko) Close() {
	// Remove the tee artefact before dropping the shell, so a big capture does
	// not stay in the asset's /tmp. Failures here are irrelevant — the file is
	// already gone as far as this process is concerned.
	if k.lastOutput != "" {
		io.WriteString(k.Stdin, fmt.Sprintf("rm -f %s\n", k.lastOutput))
		time.Sleep(200 * time.Millisecond)
	}
	// Best effort: drop the shell, then the transport.
	io.WriteString(k.Stdin, "exit\n")
	time.Sleep(300 * time.Millisecond)
	if k.Session != nil {
		k.Session.Close()
	}
	if k.Client != nil {
		k.Client.Close()
	}
}
