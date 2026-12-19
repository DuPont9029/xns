package proxy

import (
	"crypto/sha3"
	"encoding/base32"
	"strings"

	"github.com/exilens/xns/pkg/xns"
)

// OnionAddress returns the Tor v3 onion address whose identity key is the
// given MNS owner key:
//
//	base32(pubkey || SHA3-256(".onion checksum" || pubkey || 0x03)[:2] || 0x03) + ".onion"
func OnionAddress(ownerKeyHex string) (string, error) {
	pub, err := xns.DecodeOwnerKey(ownerKeyHex)
	if err != nil {
		return "", err
	}
	const version = byte(0x03)
	h := sha3.New256()
	h.Write([]byte(".onion checksum"))
	h.Write(pub[:])
	h.Write([]byte{version})
	sum := h.Sum(nil)

	raw := make([]byte, 0, 35)
	raw = append(raw, pub[:]...)
	raw = append(raw, sum[0], sum[1], version)
	return strings.ToLower(base32.StdEncoding.EncodeToString(raw)) + ".onion", nil
}
