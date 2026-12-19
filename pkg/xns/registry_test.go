package xns

import "testing"

func TestPriceForName(t *testing.T) {
	cases := map[string]uint64{
		"a":         10 * AtomicUnits,
		"abc":       10 * AtomicUnits,
		"abcd":      AtomicUnits,
		"abcde":     AtomicUnits,
		"abcdef":    AtomicUnits / 10,
		"abcdefgh":  AtomicUnits / 10,
		"abcdefghi": AtomicUnits / 50,
	}
	for name, want := range cases {
		if got := PriceForName(name); got != want {
			t.Errorf("PriceForName(%q) = %d, want %d", name, got, want)
		}
	}
}

func TestApplyOneTimePermanent(t *testing.T) {
	r := NewRegistry()
	alice := &Payload{Name: "alice", OwnerKey: "aa"}
	bob := &Payload{Name: "alice", OwnerKey: "bb"}

	if ev := r.Apply("tx0", 100, AtomicUnits-1, alice, ""); ev.Action != "ignored" || ev.Reason != ReasonInvalidAmount {
		t.Fatalf("underpaid claim: got %+v", ev)
	}
	if _, ok := r.Names["alice"]; ok {
		t.Fatal("underpaid claim must not register the name")
	}

	ev := r.Apply("tx1", 100, AtomicUnits, alice, "")
	if ev.Action != "claimed" || r.Names["alice"].ExpirationHeight != PermanentHeight {
		t.Fatalf("claim: got %+v", ev)
	}

	if ev := r.Apply("tx2", 100+10*BlocksPerYearForTest, AtomicUnits, bob, ""); ev.Reason != ReasonActiveForDifferentOwner {
		t.Fatalf("claim by other owner decades later: got %+v", ev)
	}
	if ev := r.Apply("tx3", 200, 2*AtomicUnits, alice, ""); ev.Reason != ReasonAlreadyOwned {
		t.Fatalf("second claim by same owner: got %+v", ev)
	}

	e := r.Names["alice"]
	if e.OwnerKey != "aa" || e.ExpirationHeight != PermanentHeight || len(e.SourceTxIDs) != 1 {
		t.Fatalf("entry changed: %+v", e)
	}
}

func TestApplyOverpayAccepted(t *testing.T) {
	r := NewRegistry()
	if ev := r.Apply("tx", 1, AtomicUnits, &Payload{Name: "longername", OwnerKey: "aa"}, ""); ev.Action != "claimed" {
		t.Fatalf("overpaid claim: got %+v", ev)
	}
}

// BlocksPerYearForTest is one year of 2-minute Monero blocks.
const BlocksPerYearForTest = uint64(365 * 24 * 60 * 60 / 120)
