package agentpacketrelay

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
)

// gatedDeleteBackend holds an envelope delete after it has removed the
// envelope, until release is closed: the window between an acknowledgement's
// backend delete and its index update.
type gatedDeleteBackend struct {
	*memoryBackend
	deleted chan struct{}
	release chan struct{}
}

func (b *gatedDeleteBackend) deleteEnvelope(key entryKey) error {
	err := b.memoryBackend.deleteEnvelope(key)
	close(b.deleted)
	<-b.release
	return err
}

// A download that races the acknowledgement of the same envelope, landing
// after the ack removed the bytes and before it dropped the record, answers
// 404: the envelope is being deleted. It is not a store failure, so neither
// the store-failure metric nor the store-failure log may fire.
func TestDownloadDuringAckIsNotFound(t *testing.T) {
	backend := &gatedDeleteBackend{memoryBackend: newMemoryBackend(), deleted: make(chan struct{}), release: make(chan struct{})}
	store, err := newStore(testLimits(), backend)
	if err != nil {
		t.Fatal(err)
	}
	metrics := NewMetrics()
	var logged bytes.Buffer
	relay := newTestRelayWithStore(t, store, newClock(), func(c *ServerConfig) {
		c.Metrics = metrics
		c.Logger = slog.New(slog.NewTextHandler(&logged, nil))
	})
	alice := newRecipient(t)
	env := alice.seal(t, testPacket(1), relay.clock.unix()+600)
	ctx := context.Background()
	if outcome, err := relay.client.Deposit(ctx, env.envelope); err != nil || outcome.StatusCode != 201 {
		t.Fatalf("deposit = %+v, %v", outcome, err)
	}
	acked := make(chan error, 1)
	go func() { acked <- relay.client.Ack(ctx, alice.agentID, env.id, env.secret) }()
	<-backend.deleted
	_, downloadErr := relay.client.Download(ctx, alice.agentID, env.id)
	close(backend.release)
	if err := <-acked; err != nil {
		t.Fatalf("ack: %v", err)
	}
	if !errors.Is(downloadErr, ErrNotFound) {
		t.Fatalf("a download during the acknowledgement = %v, want not found", downloadErr)
	}
	if failures := metrics.storeFailures.Load(); failures != 0 || bytes.Contains(logged.Bytes(), []byte("relay store failure")) {
		t.Fatalf("an acknowledgement in flight was reported as a store failure: metric %d, log %q", failures, logged.String())
	}
}
