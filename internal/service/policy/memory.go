package policy

// Memory remembers dangerous-command approvals for a short window, the
// kael Approval idea narrowed to one process: an approval granted with
// confirm=true is reusable for the SAME command on the SAME asset until
// it expires. It never stores the command text — the key is a hash, the
// command can carry secrets.
import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/oekit/pkg/timex"
)

type Memory struct {
	mu   sync.Mutex
	ttl  time.Duration
	hits map[string]time.Time // key → expiry
	// clk is the clock the expiry judgement reads. It defaults to
	// timex.SystemClock; tests replace it with clocktest.FakeClock and
	// Advance it past the TTL so the expiry case needs no real sleeping
	// (a Sleep-based expiry test is a flake waiting for a loaded CI box).
	clk timex.Clock
}

func NewMemory(ttl time.Duration) *Memory {
	if ttl < 0 {
		ttl = 0
	}
	return &Memory{ttl: ttl, hits: make(map[string]time.Time), clk: timex.SystemClock{}}
}

func (m *Memory) Enabled() bool      { return m.ttl > 0 }
func (m *Memory) TTL() time.Duration { return m.ttl }

func Key(asset, account, command string) string {
	// The account is part of the key: an approval given for a command run as
	// one account must not license the same command as a more privileged one.
	sum := sha256.Sum256([]byte(asset + "\x00" + account + "\x00" + strings.TrimSpace(command)))
	return hex.EncodeToString(sum[:])
}

func (m *Memory) Grant(asset, account, command string) {
	if !m.Enabled() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clk.Now()
	// 顺手清扫过期项：不扫的话 map 随每次授予单调增长，进程长跑后
	// 留一堆永远命不中也不释放的死条目。
	for k, exp := range m.hits {
		if now.After(exp) {
			delete(m.hits, k)
		}
	}
	m.hits[Key(asset, account, command)] = now.Add(m.ttl)
}

// Satisfied reports a live remembered approval and when it was granted.
func (m *Memory) Satisfied(asset, account, command string) (bool, time.Time) {
	if !m.Enabled() {
		return false, time.Time{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	exp, ok := m.hits[Key(asset, account, command)]
	if !ok || m.clk.Now().After(exp) {
		return false, time.Time{}
	}
	return true, exp.Add(-m.ttl)
}
