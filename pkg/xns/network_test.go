package xns

import (
	"fmt"
	"strings"
	"testing"

	p2address "git.gammaspectra.live/P2Pool/consensus/v5/monero/address"
	"git.gammaspectra.live/P2Pool/consensus/v5/monero/crypto/curve25519"
)

var wantAddresses = map[uint64]string{
	MainnetAddressPrefix:  "4AMNSx4H2N74MiW3qtdqsfComppBa722rQnsVrd5A5h2JsTpQxY4Qs44tf4cZJTcTS4muCfBScf6vcueyscAiA1B2agqMNS",
	StagenetAddressPrefix: "56MNSsTNXariHr1wPx9GWWTL4sEUkPb83ix4qw7gaDncg2D7ogVzsERLn52rdkhpoL4GW2MNpmUwWG8wGYwMWb5HG4uUMNS",
	TestnetAddressPrefix:  "9vMNSAeXQ4uPvEWQLdtoKuZxhtSCD4ubH7GwbwTwrvsGRGhLwwp1EKcNvqjNZr86veAVB2m4qWkmnHYA8ZAVTEaGCGczMNS",
}

func TestProtocolAddresses(t *testing.T) {
	got := map[uint64]string{
		MainnetAddressPrefix:  ProtocolAddress(false),
		StagenetAddressPrefix: ProtocolAddress(true),
		TestnetAddressPrefix:  TestnetProtocolAddress(),
	}
	for prefix, want := range wantAddresses {
		if got[prefix] != want {
			t.Errorf("prefix %d: address %s, want %s", prefix, got[prefix], want)
		}
		if !strings.HasPrefix(want[2:], "MNS") || !strings.HasSuffix(want, "MNS") {
			t.Errorf("prefix %d: address %s is not <net><any>MNS...MNS", prefix, want)
		}
	}
}

// TestSpendInputIsSmallest checks that each spend input is the first
// "MNS-<n>" whose address has MNS after the first two characters, so the
// counter was not chosen for any other reason.
func TestSpendInputIsSmallest(t *testing.T) {
	if testing.Short() {
		t.Skip("scans every smaller counter")
	}
	var zero curve25519.PublicKeyBytes
	for prefix, k := range networkKeys {
		var last uint64
		if _, err := fmt.Sscanf(k.SpendInput, "MNS-%d", &last); err != nil {
			t.Fatalf("prefix %d: bad spend input %q", prefix, k.SpendInput)
		}
		for n := uint64(0); n <= last; n++ {
			addr := string(p2address.FromRawAddress(uint8(prefix), publicKeyBytes(protocolSpendPublicKey(fmt.Sprintf("MNS-%d", n))), zero).ToBase58())
			match := strings.HasPrefix(addr[2:], "MNS")
			if match != (n == last) {
				t.Fatalf("prefix %d: MNS-%d match=%v, want spend input %s", prefix, n, match, k.SpendInput)
			}
		}
	}
}
