// Package adnlpath is the bounded, local control client for a direct transport.
// It does not confer Agent authority or own application signing keys.
package adnlpath

import (
	"context"
	"errors"
	"time"
)

const (
	MaxFrame      = 360448
	MaxQuery      = 8192
	MaxEnvelope   = 262144
	MaxAnswer     = 256
	MaxPending    = 64
	MaxIncoming   = 16
	DeliverDomain = "tos.service.agent-direct-deliver.v1\x00"
)

var (
	ErrUnavailable = errors.New("direct transport unavailable")
	ErrInvalid     = errors.New("invalid direct transport message")
	ErrCapacity    = errors.New("direct transport capacity")
	ErrClosed      = errors.New("direct channel closed")
	ErrTimeout     = errors.New("direct transport timeout")
)

// Key is the full public key of an ADNL identity, never its native short ID.
type Key [32]byte
type Channel [16]byte
type Binding struct{ Local, Peer Key }
type Info struct {
	Local         Key
	ShortID       [32]byte
	Port          uint16
	AddressPolicy string
	IPv4Egress    bool
}
type Address struct {
	Peer Key
	IPv4 [4]byte
	Port uint16
}
type Message struct {
	Binding Binding
	Body    []byte
}
type Incoming struct {
	ID        uint32
	Channel   Channel
	Binding   Binding
	Transport string
	Body      []byte
}

// Driver must honor cancellation. Incoming identity is authenticated transport
// metadata, never a value copied from an application payload or dial request.
type Driver interface {
	Info(context.Context) (Info, error)
	Dial(context.Context, Address) (Channel, error)
	Ping(context.Context, Channel, time.Duration) (Binding, error)
	Query(context.Context, Channel, []byte, time.Duration, int) (Message, error)
	Send(context.Context, Channel, []byte, time.Duration, int) (Message, error)
	Reset(context.Context, Channel, time.Duration) (Binding, error)
	CloseChannel(context.Context, Channel) error
	Receive(context.Context) (Incoming, error)
	Answer(context.Context, uint32, []byte) error
	Discard(context.Context, uint32) error
	Close() error
}
