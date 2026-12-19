package indexer

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/exilens/xns/pkg/store"
	"github.com/exilens/xns/pkg/xns"
)

const (
	ownerA = "20a16b378779e6f6cd8c7d694e22577a1abf03867a9b8b990a8b5720ebeb511d"
	ownerB = "0e110ea64d0cecdb214dbfc51a838338b493d8430f62de2e5d59df8db98048c8"
)

func peer(t *testing.T, owner string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner == "" {
			fmt.Fprintf(w, `{"found":false,"name":%q}`, r.URL.Query().Get("name"))
			return
		}
		fmt.Fprintf(w, `{"found":true,"name":%q,"owner_key":%q,"onion_address":"evil.onion","remaining_blocks":5,"finalized":true,"source_txids":["aa"]}`, r.URL.Query().Get("name"), owner)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func testServer(t *testing.T, peers ...string) *Server {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &Server{cfg: Config{Stagenet: true, Peers: peers}, ready: true, db: db}
	s.state = State{Height: 100, OverlayNames: map[string]xns.Entry{
		"example": {Name: "example", OwnerKey: ownerA, ExpirationHeight: xns.PermanentHeight, FirstClaimHeight: 50, LastUpdateHeight: 50, SourceTxIDs: []string{"aa"}},
	}}
	return s
}

func compare(t *testing.T, s *Server, name string) compareResponse {
	rec := httptest.NewRecorder()
	s.handleCompare(rec, httptest.NewRequest("GET", "/compare?name="+name, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out compareResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCompareAgree(t *testing.T) {
	out := compare(t, testServer(t, peer(t, ownerA), peer(t, ownerA)), "example")
	if !out.Agree || out.Answered != 3 || out.Network != "stagenet" {
		t.Fatalf("got %+v", out)
	}
	if !out.Self.Permanent || out.Self.OnionAddress != "ecqwwn4hphtpntmmpvuu4isxpinl6a4gpknyxgikrnlsb27lkeosjuqd.onion" {
		t.Fatalf("self %+v", out.Self)
	}
	for _, src := range out.Sources {
		if src.OnionAddress != out.Self.OnionAddress {
			t.Fatalf("peer onion address must be derived locally, got %s", src.OnionAddress)
		}
	}
}

func TestCompareDisagree(t *testing.T) {
	out := compare(t, testServer(t, peer(t, ownerA), peer(t, ownerB), peer(t, "")), "example")
	if out.Agree {
		t.Fatalf("expected disagreement: %+v", out)
	}
}

func TestCompareUnreachablePeer(t *testing.T) {
	out := compare(t, testServer(t, "http://127.0.0.1:1"), "example")
	if !out.Agree || out.Answered != 1 || out.Sources[1].OK || out.Sources[1].Error == "" {
		t.Fatalf("got %+v", out)
	}
}

func TestCompareFreeName(t *testing.T) {
	out := compare(t, testServer(t, peer(t, "")), "freename")
	if out.Self.Found || !out.Agree {
		t.Fatalf("got %+v", out)
	}
}

func TestWebPage(t *testing.T) {
	h := webHandler()
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%s: must not send CORS headers", path)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/index.html/../secret", nil))
	if rec.Code != http.StatusNotFound && !strings.Contains(rec.Header().Get("Location"), "/") {
		t.Fatalf("unexpected path served: %d", rec.Code)
	}
}
