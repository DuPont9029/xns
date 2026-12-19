package xns

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// PermanentHeight is the expiration height stored for every owned name.
// Names are bought once and never expire. It is the largest value that
// fits in a signed 64-bit SQLite INTEGER.
const PermanentHeight = uint64(math.MaxInt64)

const (
	NameSize       = 32
	OwnerKeySize   = 32
	PayloadSize    = NameSize + OwnerKeySize
	AtomicUnits    = uint64(1_000_000_000_000)
	TxExtraNonce   = byte(0x02)
	TxExtraPubKey  = byte(0x01)
	TxExtraAddKeys = byte(0x04)
)

type Payload struct {
	Name       string `json:"name"`
	OwnerKey   string `json:"owner_key"`
	PayloadHex string `json:"payload_hex"`
}

type PayloadError struct {
	Reason string
	Err    error
}

func (e PayloadError) Error() string {
	return e.Err.Error()
}

func (e PayloadError) Unwrap() error {
	return e.Err
}

func ValidName(name string) error {
	if len(name) < 1 || len(name) > NameSize {
		return fmt.Errorf("name must be 1..%d bytes", NameSize)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !isNameChar(c) {
			return errors.New("name may only contain lowercase a-z, 0-9, and -")
		}
	}
	if !isNameEdge(name[0]) {
		return errors.New("name must start with a lowercase letter or digit")
	}
	if !isNameEdge(name[len(name)-1]) {
		return errors.New("name must end with a lowercase letter or digit")
	}
	return nil
}

func EncodeName(name string) ([NameSize]byte, error) {
	var out [NameSize]byte
	if err := ValidName(name); err != nil {
		return out, err
	}
	copy(out[:], name)
	return out, nil
}

func DecodeName(raw []byte) (string, error) {
	if len(raw) != NameSize {
		return "", fmt.Errorf("name field must be %d bytes", NameSize)
	}
	end := NameSize
	for i, b := range raw {
		if b == 0 {
			end = i
			break
		}
	}
	for _, b := range raw[end:] {
		if b != 0 {
			return "", errors.New("name padding contains non-zero bytes")
		}
	}
	name := string(raw[:end])
	if err := ValidName(name); err != nil {
		return "", err
	}
	return name, nil
}

func BuildPayload(name, ownerKeyHex string) ([PayloadSize]byte, error) {
	var out [PayloadSize]byte
	name32, err := EncodeName(name)
	if err != nil {
		return out, err
	}
	owner, err := DecodeOwnerKey(ownerKeyHex)
	if err != nil {
		return out, err
	}
	copy(out[:NameSize], name32[:])
	copy(out[NameSize:], owner[:])
	return out, nil
}

func DecodePayload(raw []byte) (Payload, error) {
	if len(raw) != PayloadSize {
		return Payload{}, fmt.Errorf("payload must be %d bytes", PayloadSize)
	}
	name, err := DecodeName(raw[:NameSize])
	if err != nil {
		return Payload{}, PayloadError{Reason: ReasonInvalidName, Err: err}
	}
	owner, err := DecodeOwnerKey(hex.EncodeToString(raw[NameSize:]))
	if err != nil {
		return Payload{}, PayloadError{Reason: ReasonInvalidOwner, Err: err}
	}
	return Payload{
		Name:       name,
		OwnerKey:   hex.EncodeToString(owner[:]),
		PayloadHex: hex.EncodeToString(raw),
	}, nil
}

func DecodeOwnerKey(ownerKeyHex string) ([OwnerKeySize]byte, error) {
	var out [OwnerKeySize]byte
	raw, err := hex.DecodeString(ownerKeyHex)
	if err != nil {
		return out, err
	}
	if len(raw) != OwnerKeySize {
		return out, fmt.Errorf("owner key must be %d bytes", OwnerKeySize)
	}
	copy(out[:], raw)
	if allZero(out[:]) {
		return out, errors.New("owner key must not be all zero")
	}
	if err := validOwnerPoint(out[:]); err != nil {
		return out, err
	}
	return out, nil
}

// PriceForName returns the one-time price, in atomic units, of a name.
// Shorter names are rarer, so they cost more:
//
//	1-3 bytes  10    XMR
//	4-5 bytes  1     XMR
//	6-8 bytes  0.1   XMR
//	9+  bytes  0.02  XMR
func PriceForName(name string) uint64 {
	switch n := len(name); {
	case n <= 3:
		return 10 * AtomicUnits
	case n <= 5:
		return AtomicUnits
	case n <= 8:
		return AtomicUnits / 10
	default:
		return AtomicUnits / 50
	}
}

// CheckAmount reports whether amount pays for name. Paying more than the
// price is accepted; the whole amount is burned either way.
func CheckAmount(name string, amount uint64) error {
	price := PriceForName(name)
	if amount < price {
		return fmt.Errorf("amount %d is below the price %d for a %d-byte name", amount, price, len(name))
	}
	return nil
}

func isNameChar(c byte) bool {
	return isNameEdge(c) || c == '-'
}

func isNameEdge(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func allZero(raw []byte) bool {
	for _, b := range raw {
		if b != 0 {
			return false
		}
	}
	return true
}
