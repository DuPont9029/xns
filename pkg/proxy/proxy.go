// Package proxy is a local SOCKS5 proxy that lets a browser open MNS names.
//
// The browser connects to the proxy and asks for a host such as
// "example.mns" or "www.example.mns". The proxy looks up the name "example"
// on an MNS indexer, turns its owner key into the Tor v3 onion address of the
// service, and connects to that address through Tor. Every other host is
// passed to Tor unchanged, so nothing leaves the machine outside Tor.
package proxy

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/exilens/xns/pkg/xns"
)

// Suffix is the pseudo top-level domain served by the proxy.
const Suffix = "mns"

const (
	finalizedCache   = time.Hour
	unfinalizedCache = time.Minute
	dialTimeout      = 2 * time.Minute
)

type Config struct {
	Listen  string // address the browser connects to, e.g. 127.0.0.1:9055
	Indexer string // MNS indexer base URL
	Tor     string // Tor SOCKS5 address, e.g. 127.0.0.1:9050
}

type Server struct {
	cfg    Config
	client *http.Client

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	onion string
	until time.Time
}

// ErrNotFound means the indexer has no active owner for the name.
var ErrNotFound = errors.New("name not found")

func New(cfg Config) (*Server, error) {
	if cfg.Indexer == "" {
		return nil, errors.New("indexer is required")
	}
	if _, err := url.Parse(cfg.Indexer); err != nil {
		return nil, fmt.Errorf("invalid indexer URL: %w", err)
	}
	if cfg.Tor == "" {
		return nil, errors.New("tor SOCKS address is required")
	}
	return &Server{
		cfg:    cfg,
		client: &http.Client{Timeout: 30 * time.Second},
		cache:  make(map[string]cached),
	}, nil
}

func Run(cfg Config) error {
	s, err := New(cfg)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	log.Printf("MNS proxy listening on socks5://%s (indexer %s, tor %s)", ln.Addr(), cfg.Indexer, cfg.Tor)
	return s.Serve(ln)
}

func (s *Server) Serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.handle(conn)
	}
}

// Target returns the host Tor should connect to for a requested host:
// an MNS name becomes its onion address, anything else stays the same.
func (s *Server) Target(host string) (string, error) {
	name, ok := mnsName(host)
	if !ok {
		return host, nil
	}
	return s.resolve(name)
}

// mnsName returns the registered name inside an MNS host: the rightmost
// label before ".mns". Labels to its left are kept by the browser in the
// HTTP Host header, so the service can use them as subdomains.
func mnsName(host string) (string, bool) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if !strings.HasSuffix(host, "."+Suffix) {
		return "", false
	}
	labels := strings.Split(strings.TrimSuffix(host, "."+Suffix), ".")
	return labels[len(labels)-1], true
}

type lookupResponse struct {
	Found           bool     `json:"found"`
	Name            string   `json:"name"`
	OwnerKey        string   `json:"owner_key"`
	RemainingBlocks uint64   `json:"remaining_blocks"`
	Finalized       bool     `json:"finalized"`
	SourceTxIDs     []string `json:"source_txids"`
}

func (s *Server) resolve(name string) (string, error) {
	if err := xns.ValidName(name); err != nil {
		return "", fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	s.mu.Lock()
	c, ok := s.cache[name]
	s.mu.Unlock()
	if ok && time.Now().Before(c.until) {
		return c.onion, nil
	}

	u := strings.TrimRight(s.cfg.Indexer, "/") + "/lookup?name=" + url.QueryEscape(name)
	resp, err := s.client.Get(u)
	if err != nil {
		return "", fmt.Errorf("indexer: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("indexer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("indexer returned HTTP %d", resp.StatusCode)
	}
	var out lookupResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return "", errors.New("indexer returned invalid JSON")
	}
	if !out.Found || out.RemainingBlocks == 0 {
		return "", ErrNotFound
	}
	if out.Name != name {
		return "", errors.New("indexer returned a different name")
	}
	if len(out.SourceTxIDs) == 0 {
		return "", errors.New("indexer returned no source transactions")
	}
	onion, err := xns.OnionAddress(out.OwnerKey)
	if err != nil {
		return "", fmt.Errorf("invalid owner key from indexer: %w", err)
	}

	lifetime := finalizedCache
	if !out.Finalized {
		lifetime = unfinalizedCache
	}
	s.mu.Lock()
	s.cache[name] = cached{onion: onion, until: time.Now().Add(lifetime)}
	s.mu.Unlock()
	return onion, nil
}

// SOCKS5 reply codes (RFC 1928).
const (
	repSucceeded          = 0x00
	repGeneralFailure     = 0x01
	repHostUnreachable    = 0x04
	repCommandUnsupported = 0x07
	repAddressUnsupported = 0x08
)

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(dialTimeout))

	host, port, err := readRequest(conn)
	if err != nil {
		var se socksError
		if errors.As(err, &se) {
			writeReply(conn, se.code)
		}
		return
	}

	target, err := s.Target(host)
	if err != nil {
		log.Printf("%s: %v", host, err)
		writeReply(conn, repHostUnreachable)
		return
	}
	upstream, err := dialTor(s.cfg.Tor, target, port)
	if err != nil {
		log.Printf("%s via tor: %v", host, err)
		var se socksError
		if errors.As(err, &se) {
			writeReply(conn, se.code)
		} else {
			writeReply(conn, repGeneralFailure)
		}
		return
	}
	defer upstream.Close()
	if err := writeReply(conn, repSucceeded); err != nil {
		return
	}
	conn.SetDeadline(time.Time{})
	if target != host {
		log.Printf("%s -> %s:%d", host, target, port)
	}

	done := make(chan struct{}, 2)
	go func() { io.Copy(upstream, conn); closeWrite(upstream); done <- struct{}{} }()
	go func() { io.Copy(conn, upstream); closeWrite(conn); done <- struct{}{} }()
	<-done
	<-done
}

func closeWrite(c net.Conn) {
	if tc, ok := c.(interface{ CloseWrite() error }); ok {
		tc.CloseWrite()
	}
}

type socksError struct {
	code byte
	msg  string
}

func (e socksError) Error() string { return e.msg }

// readRequest performs the server side of a no-auth SOCKS5 CONNECT handshake
// and returns the requested host and port.
func readRequest(conn net.Conn) (string, uint16, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return "", 0, err
	}
	if hdr[0] != 0x05 {
		return "", 0, errors.New("not a SOCKS5 client")
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(conn, methods); err != nil {
		return "", 0, err
	}
	noAuth := false
	for _, m := range methods {
		if m == 0x00 {
			noAuth = true
		}
	}
	if !noAuth {
		conn.Write([]byte{0x05, 0xff})
		return "", 0, errors.New("client offers no supported auth method")
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return "", 0, err
	}

	var req [4]byte
	if _, err := io.ReadFull(conn, req[:]); err != nil {
		return "", 0, err
	}
	if req[0] != 0x05 {
		return "", 0, errors.New("bad SOCKS5 request")
	}
	host, err := readAddress(conn, req[3])
	if err != nil {
		return "", 0, err
	}
	var p [2]byte
	if _, err := io.ReadFull(conn, p[:]); err != nil {
		return "", 0, err
	}
	if req[1] != 0x01 {
		return "", 0, socksError{repCommandUnsupported, "only CONNECT is supported"}
	}
	return host, binary.BigEndian.Uint16(p[:]), nil
}

func readAddress(r io.Reader, atyp byte) (string, error) {
	switch atyp {
	case 0x01:
		var ip [4]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return "", err
		}
		return net.IP(ip[:]).String(), nil
	case 0x04:
		var ip [16]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return "", err
		}
		return net.IP(ip[:]).String(), nil
	case 0x03:
		var n [1]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return "", err
		}
		name := make([]byte, n[0])
		if _, err := io.ReadFull(r, name); err != nil {
			return "", err
		}
		return string(name), nil
	}
	return "", socksError{repAddressUnsupported, "unsupported address type"}
}

func writeReply(conn net.Conn, code byte) error {
	_, err := conn.Write([]byte{0x05, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}

// dialTor opens a CONNECT tunnel to host:port through the Tor SOCKS5 proxy.
func dialTor(torAddr, host string, port uint16) (net.Conn, error) {
	if len(host) > 255 {
		return nil, socksError{repAddressUnsupported, "host name too long"}
	}
	conn, err := net.DialTimeout("tcp", torAddr, 30*time.Second)
	if err != nil {
		return nil, fmt.Errorf("cannot reach tor at %s: %w", torAddr, err)
	}
	conn.SetDeadline(time.Now().Add(dialTimeout))
	fail := func(err error) (net.Conn, error) {
		conn.Close()
		return nil, err
	}

	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return fail(err)
	}
	var sel [2]byte
	if _, err := io.ReadFull(conn, sel[:]); err != nil {
		return fail(err)
	}
	if sel[0] != 0x05 || sel[1] != 0x00 {
		return fail(errors.New("tor refused no-auth SOCKS5"))
	}

	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
	req = append(req, host...)
	req = binary.BigEndian.AppendUint16(req, port)
	if _, err := conn.Write(req); err != nil {
		return fail(err)
	}
	var rep [4]byte
	if _, err := io.ReadFull(conn, rep[:]); err != nil {
		return fail(err)
	}
	if rep[1] != repSucceeded {
		return fail(socksError{rep[1], "tor SOCKS error " + strconv.Itoa(int(rep[1]))})
	}
	if _, err := readAddress(conn, rep[3]); err != nil {
		return fail(err)
	}
	var p [2]byte
	if _, err := io.ReadFull(conn, p[:]); err != nil {
		return fail(err)
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}
