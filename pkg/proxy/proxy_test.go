package proxy

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Example from the XNS documentation ("The xns-onion toolkit").
const (
	docOwner = "20a16b378779e6f6cd8c7d694e22577a1abf03867a9b8b990a8b5720ebeb511d"
	docOnion = "ecqwwn4hphtpntmmpvuu4isxpinl6a4gpknyxgikrnlsb27lkeosjuqd.onion"
)

func TestOnionAddress(t *testing.T) {
	got, err := OnionAddress(docOwner)
	if err != nil {
		t.Fatal(err)
	}
	if got != docOnion {
		t.Fatalf("OnionAddress = %s, want %s", got, docOnion)
	}
}

func TestMNSName(t *testing.T) {
	cases := map[string]string{
		"example.mns":     "example",
		"www.example.mns": "example",
		"EXAMPLE.MNS.":    "example",
		"example.com":     "",
		"example.mns.com": "",
		"exampleXmns":     "",
	}
	for host, want := range cases {
		got, ok := mnsName(host)
		if ok != (want != "") || got != want {
			t.Errorf("mnsName(%q) = %q, %v; want %q", host, got, ok, want)
		}
	}
}

// fakeTor is a SOCKS5 server that records the requested host and then
// answers with "hello from <host>:<port>".
func fakeTor(t *testing.T) (addr string, hosts chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	hosts = make(chan string, 10)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				host, port, err := readRequest(c)
				if err != nil {
					return
				}
				hosts <- host
				writeReply(c, repSucceeded)
				fmt.Fprintf(c, "hello from %s:%d", host, port)
			}()
		}
	}()
	return ln.Addr().String(), hosts
}

func fakeIndexer(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("name") {
		case "example":
			fmt.Fprintf(w, `{"found":true,"name":"example","owner_key":%q,"permanent":true,"remaining_blocks":9000000000000000000,"finalized":true,"source_txids":["aa"]}`, docOwner)
		default:
			fmt.Fprint(w, `{"found":false}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// socksConnect is a minimal SOCKS5 client: it returns the reply code and,
// on success, everything the remote side sends.
func socksConnect(t *testing.T, proxyAddr, host string, port uint16) (byte, string) {
	c, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte{0x05, 0x01, 0x00})
	var sel [2]byte
	if _, err := io.ReadFull(c, sel[:]); err != nil {
		t.Fatal(err)
	}
	req := append([]byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}, host...)
	req = binary.BigEndian.AppendUint16(req, port)
	c.Write(req)
	var rep [10]byte
	if _, err := io.ReadFull(c, rep[:]); err != nil {
		t.Fatal(err)
	}
	if rep[1] != repSucceeded {
		return rep[1], ""
	}
	body, _ := io.ReadAll(c)
	return rep[1], string(body)
}

func TestProxyEndToEnd(t *testing.T) {
	torAddr, hosts := fakeTor(t)
	s, err := New(Config{Indexer: fakeIndexer(t), Tor: torAddr})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go s.Serve(ln)

	// An MNS name, with a subdomain, goes to its onion address.
	code, body := socksConnect(t, ln.Addr().String(), "www.example.mns", 80)
	if code != repSucceeded || body != "hello from "+docOnion+":80" {
		t.Fatalf("www.example.mns: code %d body %q", code, body)
	}
	if h := <-hosts; h != docOnion {
		t.Fatalf("tor asked for %s, want %s", h, docOnion)
	}

	// Any other host is passed to Tor unchanged.
	code, body = socksConnect(t, ln.Addr().String(), "example.org", 443)
	if code != repSucceeded || body != "hello from example.org:443" {
		t.Fatalf("example.org: code %d body %q", code, body)
	}
	<-hosts

	// An unknown MNS name fails without reaching Tor.
	if code, _ := socksConnect(t, ln.Addr().String(), "missing.mns", 80); code != repHostUnreachable {
		t.Fatalf("missing.mns: code %d, want host unreachable", code)
	}
	select {
	case h := <-hosts:
		t.Fatalf("tor was asked for %s for an unknown name", h)
	default:
	}
}
