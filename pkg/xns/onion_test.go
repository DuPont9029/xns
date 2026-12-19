package xns

import "testing"

// Example from the XNS documentation ("The xns-onion toolkit").
func TestOnionAddress(t *testing.T) {
	const owner = "20a16b378779e6f6cd8c7d694e22577a1abf03867a9b8b990a8b5720ebeb511d"
	const want = "ecqwwn4hphtpntmmpvuu4isxpinl6a4gpknyxgikrnlsb27lkeosjuqd.onion"
	got, err := OnionAddress(owner)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("OnionAddress = %s, want %s", got, want)
	}
}
