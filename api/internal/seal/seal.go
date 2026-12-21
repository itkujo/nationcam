// Package seal keeps the streaming secrets the API has to be able to read back
// (camera addresses with their passwords, destination stream keys, a streaming
// server's agent secret) encrypted in the database (DAN-642).
//
// A sealed value is
//
//	version (1 byte, 1) | nonce (12 bytes) | AES-256-GCM ciphertext and tag
//
// with the version and the value's Place as associated data, so a value copied
// to another row or column does not open there. The key is STREAM_SECRETS_KEY.
// Losing it means entering every address again.
//
// No error or printed form in this package carries the key, a secret or a
// sealed value.
package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
)

// version is the layout and key generation of what Seal writes. A second key
// would be version 2, with Open choosing by the byte.
const version = 1

var (
	// ErrOff is returned by a nil Sealer: no key is configured.
	ErrOff = errors.New("seal: no key is configured")
	// ErrKey says the configured key is not usable.
	ErrKey = errors.New("seal: the key must be 64 hexadecimal characters (32 bytes)")
	// ErrOpen is every way a value can fail to open: another key, another
	// row, an unknown version, or damage. They are not told apart.
	ErrOpen = errors.New("seal: the value does not open with this key in this place")
)

// Place is the one row and column a value belongs to.
type Place struct{ name string }

// AgentSecret is stream_servers.agent_secret_sealed.
func AgentSecret(streamServerID int32) Place {
	return place("stream_servers.agent_secret", streamServerID)
}

// PullURL is camera_ingests.pull_url_sealed.
func PullURL(videoID int32) Place { return place("camera_ingests.pull_url", videoID) }

// RestreamURL is camera_restreams.server_url_sealed.
func RestreamURL(restreamID int32) Place { return place("camera_restreams.server_url", restreamID) }

// RestreamKey is camera_restreams.stream_key_sealed.
func RestreamKey(restreamID int32) Place { return place("camera_restreams.stream_key", restreamID) }

func place(column string, id int32) Place { return Place{fmt.Sprintf("%s:%d", column, id)} }

func (p Place) data() []byte { return append([]byte{version}, p.name...) }

// Sealer seals and opens values with one key. A nil Sealer is "off".
type Sealer struct{ aead cipher.AEAD }

// New makes a Sealer from the key as configured: 64 hexadecimal characters,
// what `openssl rand -hex 32` prints.
func New(key string) (*Sealer, error) {
	raw, err := hex.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return nil, ErrKey // not err: it can quote a character of the key
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, ErrKey
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrKey
	}
	return &Sealer{aead}, nil
}

// Seal encrypts secret for the row and column at p, under a fresh nonce.
func (s *Sealer) Seal(p Place, secret string) (Value, error) {
	if s == nil {
		return nil, ErrOff
	}
	head := 1 + s.aead.NonceSize()
	out := make([]byte, head, head+len(secret)+s.aead.Overhead())
	out[0] = version
	if _, err := rand.Read(out[1:]); err != nil {
		return nil, fmt.Errorf("seal: nonce: %w", err)
	}
	return s.aead.Seal(out, out[1:head], []byte(secret), p.data()), nil
}

// Open returns the secret sealed for p.
func (s *Sealer) Open(p Place, v Value) (string, error) {
	if s == nil {
		return "", ErrOff
	}
	head := 1 + s.aead.NonceSize()
	if len(v) < head || v[0] != version {
		return "", ErrOpen
	}
	secret, err := s.aead.Open(nil, v[1:head], v[head:], p.data())
	if err != nil {
		return "", ErrOpen
	}
	return string(secret), nil
}

// Format and LogValue keep a Sealer that is printed or logged by mistake from
// showing the key schedule inside it.
func (*Sealer) Format(f fmt.State, _ rune) { fmt.Fprint(f, "[sealer]") }

func (*Sealer) LogValue() slog.Value { return slog.StringValue("[sealer]") }

// ── Value ────────────────────────────────────────────────────────────

const redacted = "[sealed]"

// Value is a sealed value as the database holds it (a BYTEA column; nil is
// NULL). sqlc gives every *_sealed column this type, so that one that reaches
// a log line, an error or a response by mistake shows only "[sealed]".
type Value []byte

func (Value) Format(f fmt.State, _ rune) { fmt.Fprint(f, redacted) }

func (Value) LogValue() slog.Value { return slog.StringValue(redacted) }

func (Value) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

func (Value) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// BytesValue and ScanBytes are how pgx writes and reads it.
func (v Value) BytesValue() ([]byte, error) { return v, nil }

func (v *Value) ScanBytes(b []byte) error {
	if b == nil {
		*v = nil
		return nil
	}
	*v = append(Value{}, b...) // b is the driver's buffer
	return nil
}
