package agentpacketrelay

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const DefaultClientTimeout = 30 * time.Second

// maxRetryAfter caps a relay's Retry-After so a hostile relay cannot park a
// client forever.
const maxRetryAfter = 5 * time.Minute

// Client errors. A relay's error status is returned as *StatusError, which
// matches the sentinel of its status with errors.Is.
var (
	ErrNotFound    = errors.New("agentpacketrelay: relay reports not found")
	ErrForbidden   = errors.New("agentpacketrelay: relay reports the acknowledgement secret does not match")
	ErrRateLimited = errors.New("agentpacketrelay: relay rate limit reached")
	ErrUnavailable = errors.New("agentpacketrelay: relay unavailable")
	// ErrRequestTimeout is 408: the request body arrived too slowly. It is
	// retryable and is not ErrRejected.
	ErrRequestTimeout = errors.New("agentpacketrelay: relay timed out reading the request")
	ErrRejected       = errors.New("agentpacketrelay: relay rejected the request")
)

// StatusError is a relay error status with its fixed code. RetryAfter is the
// relay's Retry-After hint (zero when absent), capped at five minutes.
type StatusError struct {
	StatusCode int
	Code       string
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("agentpacketrelay: relay answered HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("agentpacketrelay: relay answered HTTP %d (%s)", e.StatusCode, e.Code)
}

// Is maps the status onto the client sentinels.
func (e *StatusError) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	case ErrForbidden:
		return e.StatusCode == http.StatusForbidden
	case ErrRateLimited:
		return e.StatusCode == http.StatusTooManyRequests
	case ErrUnavailable:
		return e.StatusCode >= 500
	case ErrRequestTimeout:
		return e.StatusCode == http.StatusRequestTimeout
	case ErrRejected:
		return e.StatusCode >= 400 && e.StatusCode < 500 && e.StatusCode != http.StatusTooManyRequests &&
			e.StatusCode != http.StatusRequestTimeout
	}
	return false
}

// RetryAfter returns the relay's Retry-After hint carried by err, if any.
func RetryAfter(err error) (time.Duration, bool) {
	var status *StatusError
	if errors.As(err, &status) && status.RetryAfter > 0 {
		return status.RetryAfter, true
	}
	return 0, false
}

func mediaType(value string) string {
	if index := strings.IndexByte(value, ';'); index >= 0 {
		value = value[:index]
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func unixNow(now time.Time) uint64 { return uint64(max(now.Unix(), 0)) }
func setCommonHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
}

// Deposit body bounds.
const (
	// DefaultMaxConcurrentDeposits holds at most 64 MiB of deposit bodies.
	DefaultMaxConcurrentDeposits = 256
	// DefaultMaxConcurrentDepositsPerClient lets one address hold 4 of the
	// 256 slots.
	DefaultMaxConcurrentDepositsPerClient = 4
	// DefaultMaxConcurrentDepositsPer48 lets one IPv6 /48, the usual
	// assignment to one site, hold 16 slots: four clients' worth. Without
	// it one /48 holder would take all 256 slots from 64 of its /64s; with
	// it, taking them all needs 16 distinct /48s or 64 IPv4 addresses.
	DefaultMaxConcurrentDepositsPer48 = 16
	// DefaultDepositReadBase and DefaultDepositMinBytesPerSecond give a
	// maximal 256 KiB body 5 s + 8 s = 13 s, well under the 30 s request
	// read timeout: 32 KiB/s is 256 kbit/s, slower than any link a relay
	// client is expected to use, while a sender trickling a body loses its
	// slot within seconds instead of half a minute.
	DefaultDepositReadBase          = 5 * time.Second
	DefaultDepositMinBytesPerSecond = 32 << 10
)
