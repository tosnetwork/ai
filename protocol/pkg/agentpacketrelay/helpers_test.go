package agentpacketrelay

import (
	"crypto/rand"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// testStart is the fake clock's origin; nothing depends on the real date.
var testStart = time.Unix(1_800_000_000, 0)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *fakeClock { return &fakeClock{now: testStart} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *fakeClock) unix() uint64 { return uint64(c.Now().Unix()) }

// recipient is a test recipient Agent with an encryption key.
type recipient struct {
	agentID string
	key     agentpacketseal.PrivateKey
	public  agentpacketseal.RecipientKey
}

func newRecipient(t testing.TB) recipient {
	t.Helper()
	var digest [32]byte
	if _, err := rand.Read(digest[:]); err != nil {
		t.Fatal(err)
	}
	agentID := agentpacketseal.AgentID(digest)
	seed, err := agentpacketseal.GenerateSeed()
	if err != nil {
		t.Fatal(err)
	}
	key, err := agentpacketseal.NewPrivateKey(agentID, seed)
	if err != nil {
		t.Fatal(err)
	}
	public, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return recipient{agentID: agentID, key: key,
		public: agentpacketseal.RecipientKey{AgentID: agentID, KeyID: key.KeyID, PublicKey: public}}
}

type sealed struct {
	envelope []byte
	secret   [32]byte
	id       [32]byte
	packet   []byte
}

func (r recipient) seal(t testing.TB, packet []byte, expires uint64) sealed {
	t.Helper()
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	envelope, err := agentpacketseal.Seal(r.public, secret, packet, expires)
	if err != nil {
		t.Fatal(err)
	}
	return sealed{envelope: envelope, secret: secret, id: agentpacketseal.AckHash(secret), packet: packet}
}

func testPacket(n int) []byte {
	return []byte(`{"test":"` + strings.Repeat("p", n) + `"}`)
}

func mustPrefix(t testing.TB, value string) netip.Prefix {
	t.Helper()
	p, e := netip.ParsePrefix(value)
	if e != nil {
		t.Fatal(e)
	}
	return p
}
