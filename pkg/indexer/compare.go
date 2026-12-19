package indexer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/exilens/xns/pkg/xns"
)

// compareSource is one indexer's answer for a name.
type compareSource struct {
	Indexer      string `json:"indexer"` // "self" or the peer's URL
	OK           bool   `json:"ok"`
	Error        string `json:"error,omitempty"`
	Found        bool   `json:"found"`
	OwnerKey     string `json:"owner_key,omitempty"`
	OnionAddress string `json:"onion_address,omitempty"`
	Permanent    bool   `json:"permanent,omitempty"`
	Finalized    bool   `json:"finalized,omitempty"`
}

type compareResponse struct {
	Name    string          `json:"name"`
	Network string          `json:"network"`
	Self    lookupResponse  `json:"self"`
	Sources []compareSource `json:"sources"`
	// Agree is true when every indexer that answered gives the same owner
	// (or agrees that the name is free). It says nothing when no peer
	// answered; Answered counts the indexers that did, this one included.
	Agree    bool `json:"agree"`
	Answered int  `json:"answered"`
}

var peerClient = &http.Client{Timeout: 10 * time.Second}

// handleCompare answers /compare?name=NAME with this indexer's lookup and the
// answers of the configured peers. Peers are fixed by the operator with
// --peer, so the page can show several independent answers without the
// browser talking to other origins.
func (s *Server) handleCompare(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/compare" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	self, status, err := s.lookup(name)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	sources := make([]compareSource, len(s.cfg.Peers)+1)
	sources[0] = sourceFromLookup("self", self)
	var wg sync.WaitGroup
	for i, peer := range s.cfg.Peers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sources[i+1] = askPeer(peer, name)
		}()
	}
	wg.Wait()

	resp := compareResponse{
		Name:    name,
		Network: xns.NetworkName(s.cfg.Stagenet),
		Self:    self,
		Sources: sources,
		Agree:   true,
	}
	for _, src := range sources {
		if !src.OK {
			continue
		}
		resp.Answered++
		if src.Found != sources[0].Found || src.OwnerKey != sources[0].OwnerKey {
			resp.Agree = false
		}
	}
	writeJSON(w, resp)
}

func sourceFromLookup(indexer string, l lookupResponse) compareSource {
	return compareSource{
		Indexer:      indexer,
		OK:           true,
		Found:        l.Found,
		OwnerKey:     l.OwnerKey,
		OnionAddress: l.OnionAddress,
		Permanent:    l.Permanent,
		Finalized:    l.Finalized,
	}
}

func askPeer(peer, name string) compareSource {
	l, err := fetchPeerLookup(peer, name)
	if err != nil {
		return compareSource{Indexer: peer, Error: err.Error()}
	}
	if l.Found {
		// Derive the onion address here rather than trusting the peer's.
		onion, err := xns.OnionAddress(l.OwnerKey)
		if err != nil {
			return compareSource{Indexer: peer, Error: "invalid owner key"}
		}
		l.OnionAddress = onion
	}
	return sourceFromLookup(peer, l)
}

func fetchPeerLookup(peer, name string) (lookupResponse, error) {
	u := strings.TrimRight(peer, "/") + "/lookup?name=" + url.QueryEscape(name)
	resp, err := peerClient.Get(u)
	if err != nil {
		return lookupResponse{}, errors.New("unreachable")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return lookupResponse{}, errors.New("unreachable")
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return lookupResponse{}, errors.New(e.Error)
		}
		return lookupResponse{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var l lookupResponse
	if err := json.Unmarshal(body, &l); err != nil {
		return lookupResponse{}, errors.New("invalid response")
	}
	if l.Name != name && l.Found {
		return lookupResponse{}, errors.New("answered for a different name")
	}
	l.Name = name
	if l.Found && l.RemainingBlocks == 0 {
		l.Found = false
	}
	return l, nil
}
