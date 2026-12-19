package xns

import "encoding/json"

type Event struct {
	TxID                     string `json:"txid"`
	Height                   uint64 `json:"height"`
	Amount                   uint64 `json:"amount_atomic"`
	Years                    uint64 `json:"years,omitempty"`
	Name                     string `json:"name,omitempty"`
	OwnerKey                 string `json:"owner_key,omitempty"`
	Action                   string `json:"action"`
	Reason                   string `json:"reason,omitempty"`
	PreviousExpirationHeight uint64 `json:"previous_expiration_height,omitempty"`
	ExpirationHeight         uint64 `json:"expiration_height,omitempty"`
}

// MarshalJSON hides the PermanentHeight sentinel: an event for a permanent
// name reports permanent=true and no expiration height.
func (e Event) MarshalJSON() ([]byte, error) {
	type plain Event
	out := struct {
		plain
		Permanent bool `json:"permanent,omitempty"`
	}{plain: plain(e)}
	if out.ExpirationHeight == PermanentHeight {
		out.ExpirationHeight = 0
		out.Permanent = true
	}
	if out.PreviousExpirationHeight == PermanentHeight {
		out.PreviousExpirationHeight = 0
	}
	return json.Marshal(out)
}

const (
	ReasonInvalidAmount           = "INVALID_AMOUNT"
	ReasonInvalidName             = "INVALID_NAME"
	ReasonInvalidOwner            = "INVALID_OWNER"
	ReasonInvalidPayload          = "INVALID_PAYLOAD"
	ReasonActiveForDifferentOwner = "ACTIVE_FOR_DIFFERENT_OWNER"
	ReasonAlreadyOwned            = "ALREADY_OWNED"
)

type Entry struct {
	Name             string   `json:"name"`
	OwnerKey         string   `json:"owner_key"`
	ExpirationHeight uint64   `json:"expiration_height"`
	FirstClaimHeight uint64   `json:"first_claim_height"`
	LastUpdateHeight uint64   `json:"last_update_height"`
	SourceTxIDs      []string `json:"source_txids"`
}

type Registry struct {
	Names map[string]Entry
}

func NewRegistry() Registry {
	return Registry{Names: make(map[string]Entry)}
}

func (r Registry) Apply(txid string, height, amount uint64, payload *Payload, invalid string) Event {
	var existing *Entry
	if payload != nil {
		if e, ok := r.Names[payload.Name]; ok {
			existing = &e
		}
	}
	event, entry := ApplyClaim(existing, txid, height, amount, payload, invalid)
	if entry != nil {
		r.Names[entry.Name] = *entry
	}
	return event
}

// ApplyClaim applies one protocol transfer to the current entry for its name
// (nil if the name was never claimed). Names are bought once and never expire:
// the first valid claim that pays PriceForName owns the name forever, and every
// later claim for it is ignored. The returned entry is non-nil only when the
// registry changes.
func ApplyClaim(existing *Entry, txid string, height, amount uint64, payload *Payload, invalid string) (Event, *Entry) {
	if payload == nil {
		if invalid == "" {
			invalid = ReasonInvalidPayload
		}
		return Event{TxID: txid, Height: height, Amount: amount, Action: "ignored", Reason: invalid}, nil
	}
	name := payload.Name
	owner := payload.OwnerKey
	if err := CheckAmount(name, amount); err != nil {
		return Event{TxID: txid, Height: height, Amount: amount, Name: name, OwnerKey: owner, Action: "ignored", Reason: ReasonInvalidAmount}, nil
	}
	if existing != nil {
		reason := ReasonActiveForDifferentOwner
		if existing.OwnerKey == owner {
			reason = ReasonAlreadyOwned
		}
		return Event{TxID: txid, Height: height, Amount: amount, Name: name, OwnerKey: owner, Action: "ignored", Reason: reason}, nil
	}
	entry := Entry{
		Name:             name,
		OwnerKey:         owner,
		ExpirationHeight: PermanentHeight,
		FirstClaimHeight: height,
		LastUpdateHeight: height,
		SourceTxIDs:      []string{txid},
	}
	return Event{TxID: txid, Height: height, Amount: amount, Name: name, OwnerKey: owner, Action: "claimed", ExpirationHeight: PermanentHeight}, &entry
}
