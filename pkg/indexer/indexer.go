package indexer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/exilens/xns/pkg/monero"
	"github.com/exilens/xns/pkg/store"
	"github.com/exilens/xns/pkg/xns"

	"golang.org/x/crypto/sha3"
)

type Config struct {
	Mainnet  bool
	Stagenet bool
	Node     string
	Listen   string
	DataDir  string
	// Peers are other MNS indexers that /compare asks for the same name, so
	// users can see whether independent indexers agree.
	Peers []string
}

type State struct {
	Height             uint64               `json:"height"`
	DurableHeight      uint64               `json:"durable_height"`
	Events             []xns.Event          `json:"-"`
	Names              map[string]xns.Entry `json:"-"`
	OverlayEvents      []xns.Event          `json:"overlay_events"`
	OverlayEventByTxID map[string]xns.Event `json:"-"`
	OverlayNames       map[string]xns.Entry `json:"overlay_names"`
	Updated            time.Time            `json:"updated"`
}

type lookupResponse struct {
	Found            bool     `json:"found"`
	Name             string   `json:"name"`
	OwnerKey         string   `json:"owner_key,omitempty"`
	OnionAddress     string   `json:"onion_address,omitempty"`
	Permanent        bool     `json:"permanent,omitempty"`
	ExpirationHeight uint64   `json:"expiration_height,omitempty"`
	RemainingBlocks  uint64   `json:"remaining_blocks,omitempty"`
	Finalized        bool     `json:"finalized"`
	SourceTxIDs      []string `json:"source_txids,omitempty"`
}

type nameResponse struct {
	Name             string   `json:"name"`
	OwnerKey         string   `json:"owner_key"`
	Permanent        bool     `json:"permanent"`
	ExpirationHeight uint64   `json:"expiration_height,omitempty"`
	FirstClaimHeight uint64   `json:"first_claim_height"`
	LastUpdateHeight uint64   `json:"last_update_height"`
	RemainingBlocks  uint64   `json:"remaining_blocks,omitempty"`
	Active           bool     `json:"active"`
	Finalized        bool     `json:"finalized"`
	SourceTxIDs      []string `json:"source_txids"`
}

type listResponse[T any] struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
	Count  int `json:"count"`
	Items  []T `json:"items"`
}

type scanResult struct {
	State           State
	Durable         store.Snapshot
	DurableHash     string
	PromoteEvents   []xns.Event
	Rebuild         bool
	VisibleNames    int
	DurableNames    int
	ProcessedEvents int
}

type Server struct {
	cfg    Config
	wallet monero.WalletClient
	daemon monero.DaemonClient
	db     *store.DB

	mu     sync.RWMutex
	state  State
	ready  bool
	scanMu sync.Mutex

	walletRPC *rpcProcess
}

type rpcProcess struct {
	cmd      *exec.Cmd
	log      *os.File
	logPath  string
	done     chan struct{}
	stopOnce sync.Once
}

func Run(cfg Config) error {
	if cfg.Mainnet == cfg.Stagenet {
		return errors.New("specify exactly one of mainnet or stagenet")
	}
	if cfg.Node == "" {
		return errors.New("node is required")
	}
	if cfg.Listen == "" {
		return errors.New("listen address is required")
	}
	if cfg.DataDir == "" {
		return errors.New("data directory is required")
	}
	signalCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(signalCtx)
	defer cancel()
	wallet, proc, err := protocolWallet(cfg)
	if err != nil {
		return err
	}
	defer proc.stop()
	db, err := store.Open(filepath.Join(cfg.DataDir, "xns.db"))
	if err != nil {
		return err
	}
	daemon := monero.NewDaemon(cfg.Node)
	snap, err := db.LoadMeta()
	if err != nil {
		_ = db.Close()
		return err
	}
	staleDB := snap.ProtocolAddress != xns.ProtocolAddress(cfg.Stagenet) &&
		(snap.ProtocolAddress != "" || snap.Height != 0)
	if staleDB {
		_ = db.Close()
		if err := removeDBFiles(filepath.Join(cfg.DataDir, "xns.db")); err != nil {
			return err
		}
		db, err = store.Open(filepath.Join(cfg.DataDir, "xns.db"))
		if err != nil {
			return err
		}
		snap = store.Snapshot{Names: make(map[string]xns.Entry)}
	}
	defer db.Close()
	if hasStoredState(snap) && snap.StateVersion != store.CurrentStateVersion {
		snap = store.Snapshot{Names: make(map[string]xns.Entry)}
	} else if ok, err := snapshotMatchesChain(snap, daemon); err != nil {
		log.Printf("stored state not served: %v", err)
		snap = store.Snapshot{Names: make(map[string]xns.Entry)}
	} else if !ok {
		log.Print("stored state not served: durable block hash changed")
		snap = store.Snapshot{Names: make(map[string]xns.Entry)}
	}

	s := &Server{
		cfg:    cfg,
		wallet: wallet,
		daemon: daemon,
		db:     db,
		state: State{
			Height:             snap.Height,
			DurableHeight:      snap.Height,
			OverlayNames:       make(map[string]xns.Entry),
			OverlayEventByTxID: make(map[string]xns.Event),
			Updated:            time.Now().UTC(),
		},

		walletRPC: proc,
	}
	defer func() {
		s.walletRPC.stop()
	}()

	var scans sync.WaitGroup
	startScan := func() {
		scans.Add(1)
		go func() {
			defer scans.Done()
			if err := s.scanAndStore(); err != nil {
				log.Printf("scan: %v", err)
			}
		}()
	}
	startScan()
	go s.loop(ctx, startScan)

	mux := http.NewServeMux()
	mux.HandleFunc("/lookup", s.handleLookup)
	mux.HandleFunc("/names", s.handleNames)
	mux.HandleFunc("/names/", s.handleName)
	mux.HandleFunc("/events", s.handleEvents)
	mux.HandleFunc("/events/", s.handleEvent)
	mux.HandleFunc("/compare", s.handleCompare)
	mux.HandleFunc("/status", s.handleStatus)
	mux.Handle("/", webHandler())
	httpServer := &http.Server{Addr: cfg.Listen, Handler: mux}
	errs := make(chan error, 1)
	go func() {
		log.Printf("indexer listening on %s", cfg.Listen)
		errs <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errs:
		cancel()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		proc.stop()
		scans.Wait()
		return err
	case <-ctx.Done():
		proc.stop()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return err
		}
		scans.Wait()
		return nil
	}
}

func snapshotMatchesChain(snap store.Snapshot, daemon monero.DaemonClient) (bool, error) {
	empty := snap.Height == 0 && len(snap.Names) == 0 && len(snap.Events) == 0
	if empty {
		return true, nil
	}
	if snap.Height == 0 || snap.BlockHash == "" {
		return false, errors.New("stored state has no durable block anchor")
	}
	hash, err := daemon.BlockHash(snap.Height)
	if err != nil {
		return false, err
	}
	return hash == snap.BlockHash, nil
}

func protocolWallet(cfg Config) (monero.WalletClient, *rpcProcess, error) {
	walletDir := filepath.Join(cfg.DataDir, "wallet")
	if err := os.MkdirAll(walletDir, 0o700); err != nil {
		return monero.WalletClient{}, nil, err
	}
	walletFile := filepath.Join(walletDir, "xns_protocol_view")
	port, err := freePort()
	if err != nil {
		return monero.WalletClient{}, nil, err
	}
	var proc *rpcProcess
	if _, err := os.Stat(walletFile + ".keys"); err == nil {
		proc, err = startWalletRPC(cfg, port, filepath.Join(cfg.DataDir, "wallet-rpc.log"), walletFile, "")
	} else {
		proc, err = startWalletRPC(cfg, port, filepath.Join(cfg.DataDir, "wallet-rpc.log"), "", walletDir)
	}
	if err != nil {
		return monero.WalletClient{}, nil, err
	}
	wallet := monero.NewWallet(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err := waitWallet(wallet, proc); err != nil {
		proc.stop()
		return monero.WalletClient{}, nil, err
	}
	if _, err := os.Stat(walletFile + ".keys"); err == nil {
		ok, err := walletAddressMatches(wallet, xns.ProtocolAddress(cfg.Stagenet))
		if err != nil {
			proc.stop()
			return monero.WalletClient{}, nil, err
		}
		if !ok {
			proc.stop()
			if err := removeWalletFiles(walletFile); err != nil {
				return monero.WalletClient{}, nil, err
			}
			return protocolWallet(cfg)
		}
	}
	if _, err := os.Stat(walletFile + ".keys"); os.IsNotExist(err) {
		if err := wallet.Call("generate_from_keys", map[string]any{
			"restore_height": xns.ProtocolRestoreHeight(cfg.Stagenet),
			"filename":       "xns_protocol_view",
			"address":        xns.ProtocolAddress(cfg.Stagenet),
			"viewkey":        xns.ProtocolViewSecret(cfg.Stagenet),
			"password":       "",
			"language":       "English",
		}, nil); err != nil {
			proc.stop()
			return monero.WalletClient{}, nil, err
		}
	}
	return wallet, proc, nil
}

func walletAddressMatches(wallet monero.WalletClient, want string) (bool, error) {
	var out struct {
		Address string `json:"address"`
	}
	if err := wallet.Call("get_address", map[string]any{"account_index": 0}, &out); err != nil {
		return false, err
	}
	return out.Address == want, nil
}

func removeWalletFiles(walletFile string) error {
	for _, path := range []string{walletFile, walletFile + ".keys", walletFile + ".address.txt"} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func removeDBFiles(dbFile string) error {
	for _, path := range []string{dbFile, dbFile + "-wal", dbFile + "-shm"} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func startWalletRPC(cfg Config, port int, logPath, walletFile, walletDir string) (*rpcProcess, error) {
	args := []string{
		"--rpc-bind-ip", "127.0.0.1",
		"--rpc-bind-port", strconv.Itoa(port),
		"--disable-rpc-login",
		"--non-interactive",
		"--no-initial-sync",
		"--log-file", logPath,
		"--log-level", "0",
		"--daemon-address", cfg.Node,
		"--trusted-daemon",
	}
	if cfg.Stagenet {
		args = append(args, "--stagenet")
	}
	if walletFile != "" {
		args = append(args, "--wallet-file", walletFile, "--password", "")
	}
	if walletDir != "" {
		args = append(args, "--wallet-dir", walletDir)
	}
	f, err := os.OpenFile(logPath+".stdout", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("monero-wallet-rpc", args...)
	cmd.Stdout = f
	cmd.Stderr = f
	if err := cmd.Start(); err != nil {
		f.Close()
		return nil, err
	}
	p := &rpcProcess{cmd: cmd, log: f, logPath: logPath + ".stdout", done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

func (p *rpcProcess) stop() {
	if p == nil || p.cmd == nil {
		return
	}
	p.stopOnce.Do(func() {
		select {
		case <-p.done:
		default:
			_ = p.cmd.Process.Signal(os.Interrupt)
		}
		select {
		case <-p.done:
		case <-time.After(10 * time.Second):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
		if p.log != nil {
			_ = p.log.Close()
		}
	})
}

func waitWallet(rpc monero.WalletClient, proc *rpcProcess) error {
	deadline := time.Now().Add(30 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		select {
		case <-proc.done:
			return fmt.Errorf("wallet-rpc exited early; see %s", proc.logPath)
		default:
		}
		if err := rpc.Call("get_version", map[string]any{}, nil); err == nil {
			return nil
		} else {
			last = err
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("wallet-rpc did not become ready: %w", last)
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func (s *Server) loop(ctx context.Context, scan func()) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			scan()
		}
	}
}

func (s *Server) scanAndStore() error {
	if !s.scanMu.TryLock() {
		return nil
	}
	defer s.scanMu.Unlock()
	start := time.Now()
	result, err := s.scan()
	if err != nil {
		return err
	}
	if result.Rebuild {
		if err := s.db.Save(result.Durable); err != nil {
			return err
		}
	} else {
		if err := s.db.Promote(result.Durable.Height, result.DurableHash, xns.ProtocolAddress(s.cfg.Stagenet), result.PromoteEvents); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.state = result.State
	s.ready = true
	s.mu.Unlock()
	logScanDone(time.Since(start), result)
	return nil
}

func logScanDone(elapsed time.Duration, result scanResult) {
	elapsed = elapsed.Round(time.Second)
	if result.Rebuild {
		log.Printf("scan: done in %s, rebuilt durable state at height %d with %d names", elapsed, result.Durable.Height, result.DurableNames)
		return
	}
	if result.ProcessedEvents == 0 {
		log.Printf("scan: done in %s, durable height %d, %d active names", elapsed, result.Durable.Height, result.DurableNames)
		return
	}
	log.Printf("scan: done in %s, durable height %d, processed %d recent events, promoted %d", elapsed, result.Durable.Height, result.ProcessedEvents, len(result.PromoteEvents))
}

func hasStoredState(snap store.Snapshot) bool {
	return snap.Height != 0 || snap.BlockHash != "" || snap.ProtocolAddress != ""
}

func overlayState(visible, durable State) State {
	overlay := State{
		Height:             visible.Height,
		DurableHeight:      durable.Height,
		Updated:            visible.Updated,
		OverlayNames:       make(map[string]xns.Entry),
		OverlayEventByTxID: make(map[string]xns.Event),
	}
	for _, event := range visible.EventsAfter(durable.Height) {
		overlay.OverlayEvents = append(overlay.OverlayEvents, event)
		overlay.OverlayEventByTxID[event.TxID] = event
		if event.Name == "" {
			continue
		}
		if entry, ok := visible.Names[event.Name]; ok {
			overlay.OverlayNames[event.Name] = entry
		}
	}
	return overlay
}

func (s State) EventsAfter(height uint64) []xns.Event {
	var out []xns.Event
	for _, event := range s.Events {
		if event.Height > height {
			out = append(out, event)
		}
	}
	return out
}

func (s *Server) scan() (scanResult, error) {
	result, err := s.scanIncrementalOnce()
	if err == nil || !isDeepReorg(err) {
		return result, err
	}
	log.Print("scan: deep reorg detected, rebuilding protocol wallet cache")
	s.mu.Lock()
	s.ready = false
	s.mu.Unlock()
	if err := s.rebuildWallet(); err != nil {
		return scanResult{}, err
	}
	return s.scanFullOnce()
}

func (s *Server) scanIncrementalOnce() (scanResult, error) {
	walletHeight, tipHash, err := s.refreshAndCheckWallet()
	if err != nil {
		return scanResult{}, err
	}
	snap, err := s.db.LoadMeta()
	if err != nil {
		return scanResult{}, err
	}
	if snap.ProtocolAddress != xns.ProtocolAddress(s.cfg.Stagenet) && (snap.ProtocolAddress != "" || snap.Height != 0) {
		return scanResult{}, errors.New("stored state belongs to another XNS protocol address")
	}
	if hasStoredState(snap) && snap.StateVersion != store.CurrentStateVersion {
		log.Print("scan: state version changed, rebuilding full state")
		return s.scanFullFromWallet(walletHeight, tipHash)
	}
	if snap.Height == 0 || snap.BlockHash == "" {
		log.Print("scan: no durable anchor, rebuilding full state")
		return s.scanFullFromWallet(walletHeight, tipHash)
	}
	if ok, err := snapshotMatchesChain(snap, s.daemon); err != nil {
		return scanResult{}, err
	} else if !ok {
		log.Print("scan: durable block hash changed, rebuilding full state")
		return s.scanFullFromWallet(walletHeight, tipHash)
	}
	if snap.Height >= walletHeight {
		return scanResult{}, fmt.Errorf("wallet height %d is not past durable height %d", walletHeight, snap.Height)
	}

	transfers, err := s.walletTransfers(snap.Height + 1)
	if err != nil {
		return scanResult{}, err
	}
	var recent []monero.Transfer
	for _, transfer := range transfers {
		if transfer.Height > snap.Height {
			recent = append(recent, transfer)
		}
	}
	blocks, err := s.sortTransfers(recent, walletHeight)
	if err != nil {
		return scanResult{}, err
	}

	durable := max(snap.Height, durableHeight(walletHeight, 10))
	var events, promote []xns.Event
	overlayNames := make(map[string]xns.Entry)
	overlayEventByTxID := make(map[string]xns.Event)
	working := make(map[string]xns.Entry)

	for _, transfer := range recent {
		payload, invalid, err := s.payloadForTx(transfer)
		if err != nil {
			return scanResult{}, err
		}
		event, err := s.applyIncremental(working, transfer, payload, invalid)
		if err != nil {
			return scanResult{}, err
		}
		events = append(events, event)
		if event.Height <= durable {
			promote = append(promote, event)
		} else {
			overlayEventByTxID[event.TxID] = event
			if event.Action == "claimed" || event.Action == "renewed" {
				overlayNames[event.Name] = working[event.Name]
			}
		}
	}

	durableHash := ""
	if durable > 0 {
		if block, ok := blocks[durable]; ok {
			durableHash = block.Hash
		} else {
			durableHash, err = s.daemon.BlockHash(durable)
			if err != nil {
				return scanResult{}, err
			}
		}
	}
	if err := s.checkTipUnchanged(walletHeight, tipHash); err != nil {
		return scanResult{}, err
	}
	durableNames, err := s.db.CountNames()
	if err != nil {
		return scanResult{}, err
	}
	for _, event := range promote {
		if event.Action != "claimed" {
			continue
		}
		if _, err := s.db.LookupName(event.Name); errors.Is(err, sql.ErrNoRows) {
			durableNames++
		} else if err != nil {
			return scanResult{}, err
		}
	}
	visibleNames := durableNames
	for name := range overlayNames {
		if _, err := s.db.LookupName(name); errors.Is(err, sql.ErrNoRows) {
			visibleNames++
		} else if err != nil {
			return scanResult{}, err
		}
	}
	now := time.Now().UTC()
	return scanResult{
		State: State{
			Height:             walletHeight,
			DurableHeight:      durable,
			OverlayEvents:      overlayEvents(events, durable),
			OverlayEventByTxID: overlayEventByTxID,
			OverlayNames:       overlayNames,
			Updated:            now,
		},
		Durable: store.Snapshot{
			Height:          durable,
			BlockHash:       durableHash,
			ProtocolAddress: xns.ProtocolAddress(s.cfg.Stagenet),
		},
		DurableHash:     durableHash,
		PromoteEvents:   promote,
		VisibleNames:    visibleNames,
		DurableNames:    durableNames,
		ProcessedEvents: len(events),
	}, nil
}

func (s *Server) scanFullOnce() (scanResult, error) {
	walletHeight, tipHash, err := s.refreshAndCheckWallet()
	if err != nil {
		return scanResult{}, err
	}
	return s.scanFullFromWallet(walletHeight, tipHash)
}

func (s *Server) scanFullFromWallet(walletHeight uint64, tipHash string) (scanResult, error) {
	transfers, err := s.walletTransfers(0)
	if err != nil {
		return scanResult{}, err
	}
	blocks, err := s.sortTransfers(transfers, walletHeight)
	if err != nil {
		return scanResult{}, err
	}
	visibleReg := xns.NewRegistry()
	durableReg := xns.NewRegistry()
	var visibleEvents, durableEvents []xns.Event
	durable := durableHeight(walletHeight, 10)

	for _, t := range transfers {
		payload, invalid, err := s.payloadForTx(t)
		if err != nil {
			return scanResult{}, err
		}
		ev := visibleReg.Apply(t.TxID, t.Height, t.Amount, payload, invalid)
		visibleEvents = append(visibleEvents, ev)
		if t.Height <= durable {
			dev := durableReg.Apply(t.TxID, t.Height, t.Amount, payload, invalid)
			durableEvents = append(durableEvents, dev)
		}
	}

	durableHash := ""
	if durable > 0 {
		if block, ok := blocks[durable]; ok {
			durableHash = block.Hash
		} else {
			durableHash, err = s.daemon.BlockHash(durable)
			if err != nil {
				return scanResult{}, err
			}
		}
	}
	if err := s.checkTipUnchanged(walletHeight, tipHash); err != nil {
		return scanResult{}, err
	}
	visible := State{Height: walletHeight, Events: visibleEvents, Names: visibleReg.Names, Updated: time.Now().UTC()}
	durableState := State{Height: durable, Events: durableEvents, Names: durableReg.Names}
	return scanResult{
		State: overlayState(visible, durableState),
		Durable: store.Snapshot{
			Height:          durable,
			BlockHash:       durableHash,
			ProtocolAddress: xns.ProtocolAddress(s.cfg.Stagenet),
			Names:           durableReg.Names,
			Events:          durableEvents,
		},
		DurableHash:     durableHash,
		Rebuild:         true,
		VisibleNames:    len(visibleReg.Names),
		DurableNames:    len(durableReg.Names),
		ProcessedEvents: len(visibleEvents),
	}, nil
}

func isDeepReorg(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "reorg exceeds maximum allowed depth")
}

func (s *Server) rebuildWallet() error {
	s.walletRPC.stop()
	walletFile := filepath.Join(s.cfg.DataDir, "wallet", "xns_protocol_view")
	if err := removeWalletFiles(walletFile); err != nil {
		return err
	}
	wallet, proc, err := protocolWallet(s.cfg)
	if err != nil {
		return err
	}
	s.wallet = wallet
	s.walletRPC = proc
	return nil
}

func (s *Server) walletHeight() (uint64, error) {
	var out struct {
		Height uint64 `json:"height"`
	}
	if err := s.wallet.Call("get_height", map[string]any{}, &out); err != nil {
		return 0, err
	}
	return out.Height, nil
}

func (s *Server) refreshAndCheckWallet() (uint64, string, error) {
	if err := s.wallet.Call("refresh", map[string]any{}, nil); err != nil {
		return 0, "", err
	}
	walletHeight, err := s.walletHeight()
	if err != nil {
		return 0, "", err
	}
	daemonHeight, err := s.daemon.GetHeight()
	if err != nil {
		return 0, "", err
	}
	if walletHeight == 0 || walletHeight > daemonHeight {
		return 0, "", fmt.Errorf("wallet height %d is inconsistent with daemon height %d", walletHeight, daemonHeight)
	}
	tipHash, err := s.daemon.BlockHash(walletHeight - 1)
	if err != nil {
		return 0, "", err
	}
	return walletHeight, tipHash, nil
}

func (s *Server) checkTipUnchanged(walletHeight uint64, tipHash string) error {
	endTipHash, err := s.daemon.BlockHash(walletHeight - 1)
	if err != nil {
		return err
	}
	if endTipHash != tipHash {
		return errors.New("chain changed during scan")
	}
	return nil
}

func (s *Server) walletTransfers(minHeight uint64) ([]monero.Transfer, error) {
	var tr monero.GetTransfersResult
	params := map[string]any{
		"in":            true,
		"out":           false,
		"pending":       false,
		"failed":        false,
		"pool":          false,
		"account_index": 0,
	}
	if minHeight > 0 {
		params["min_height"] = minHeight
	}
	err := s.wallet.Call("get_transfers", params, &tr)
	if err != nil {
		return nil, err
	}
	return tr.In, nil
}

func (s *Server) sortTransfers(transfers []monero.Transfer, walletHeight uint64) (map[uint64]monero.Block, error) {
	blocks := make(map[uint64]monero.Block)
	keys := make(map[string][]byte)
	for _, t := range transfers {
		if t.Height == 0 || t.Height >= walletHeight {
			return nil, fmt.Errorf("transfer %s has invalid height %d at wallet height %d", t.TxID, t.Height, walletHeight)
		}
		block, ok := blocks[t.Height]
		if !ok {
			var err error
			block, err = s.daemon.Block(t.Height)
			if err != nil {
				return nil, err
			}
			blocks[t.Height] = block
		}
		if !contains(block.TxHashes, t.TxID) {
			return nil, fmt.Errorf("transfer %s is not in canonical block %d", t.TxID, t.Height)
		}
		raw, err := hex.DecodeString(block.Hash)
		if err != nil {
			return nil, err
		}
		if _, ok := keys[t.TxID]; !ok {
			keys[t.TxID] = sameBlockKey(raw, t.TxID)
		}
	}
	sort.Slice(transfers, func(i, j int) bool {
		if transfers[i].Height != transfers[j].Height {
			return transfers[i].Height < transfers[j].Height
		}
		cmp := bytes.Compare(keys[transfers[i].TxID], keys[transfers[j].TxID])
		if cmp != 0 {
			return cmp < 0
		}
		return transfers[i].TxID < transfers[j].TxID
	})
	return blocks, nil
}

func (s *Server) applyIncremental(working map[string]xns.Entry, transfer monero.Transfer, payload *xns.Payload, invalid string) (xns.Event, error) {
	var existing *xns.Entry
	if payload != nil {
		e, ok, err := s.incrementalEntry(working, payload.Name)
		if err != nil {
			return xns.Event{}, err
		}
		if ok {
			existing = &e
		}
	}
	event, entry := xns.ApplyClaim(existing, transfer.TxID, transfer.Height, transfer.Amount, payload, invalid)
	if entry != nil {
		working[entry.Name] = *entry
	}
	return event, nil
}

func (s *Server) incrementalEntry(working map[string]xns.Entry, name string) (xns.Entry, bool, error) {
	if entry, ok := working[name]; ok {
		return entry, true, nil
	}
	entry, err := s.db.LookupName(name)
	if errors.Is(err, sql.ErrNoRows) {
		return xns.Entry{}, false, nil
	}
	if err != nil {
		return xns.Entry{}, false, err
	}
	working[name] = entry
	return entry, true, nil
}

func overlayEvents(events []xns.Event, durableHeight uint64) []xns.Event {
	var out []xns.Event
	for _, event := range events {
		if event.Height > durableHeight {
			out = append(out, event)
		}
	}
	return out
}

func max(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func sameBlockKey(blockHash []byte, txid string) []byte {
	txHash, err := hex.DecodeString(txid)
	if err != nil {
		txHash = []byte(txid)
	}
	h := sha3.NewLegacyKeccak256()
	h.Write(blockHash)
	h.Write(txHash)
	return h.Sum(nil)
}

func (s *Server) payloadForTx(transfer monero.Transfer) (*xns.Payload, string, error) {
	txs, err := s.daemon.GetTransactions([]string{transfer.TxID}, true)
	if err != nil {
		return nil, "", err
	}
	if txs.Status != "OK" {
		return nil, "", fmt.Errorf("daemon returned %s for transaction %s", txs.Status, transfer.TxID)
	}
	if len(txs.Txs) != 1 {
		return nil, "", fmt.Errorf("daemon returned %d transactions for %s", len(txs.Txs), transfer.TxID)
	}
	tx := txs.Txs[0]
	if tx.Hash != transfer.TxID || tx.InPool || tx.BlockHeight != transfer.Height {
		return nil, "", fmt.Errorf("transaction %s does not match canonical wallet transfer", transfer.TxID)
	}
	extra, err := monero.DecodeExtra(tx.AsJSON)
	if err != nil {
		return nil, xns.ReasonInvalidPayload, nil
	}
	payloads, err := xns.ExtractPayloads(extra)
	if err != nil {
		var payloadErr xns.PayloadError
		if errors.As(err, &payloadErr) {
			return nil, payloadErr.Reason, nil
		}
		return nil, xns.ReasonInvalidPayload, nil
	}
	if len(payloads) == 0 {
		return nil, xns.ReasonInvalidPayload, nil
	}
	if len(payloads) > 1 {
		return nil, xns.ReasonInvalidPayload, nil
	}
	return &payloads[0], "", nil
}

func durableHeight(height, confs uint64) uint64 {
	if height <= confs {
		return 0
	}
	return height - confs
}

func (s *Server) handleLookup(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/lookup" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	resp, status, err := s.lookup(strings.TrimSpace(r.URL.Query().Get("name")))
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, resp)
}

// lookup answers a /lookup query. On error it also returns the HTTP status.
func (s *Server) lookup(name string) (lookupResponse, int, error) {
	if err := xns.ValidName(name); err != nil {
		return lookupResponse{}, http.StatusBadRequest, err
	}
	s.mu.RLock()
	ready := s.ready
	height := s.state.Height
	entry, overlay := s.state.OverlayNames[name]
	s.mu.RUnlock()
	if !ready {
		return lookupResponse{}, http.StatusServiceUnavailable, errors.New("indexer is synchronizing")
	}
	if !overlay {
		var err error
		entry, err = s.db.LookupName(name)
		if errors.Is(err, sql.ErrNoRows) {
			return lookupResponse{Found: false, Name: name}, 0, nil
		}
		if err != nil {
			log.Printf("lookup %s: %v", name, err)
			return lookupResponse{}, http.StatusInternalServerError, errors.New("indexer storage error")
		}
	}
	if entry.ExpirationHeight <= height {
		return lookupResponse{Found: false, Name: name}, 0, nil
	}
	expiration, remaining, permanent := expiryView(entry, height)
	onion, _ := xns.OnionAddress(entry.OwnerKey)
	return lookupResponse{
		Found:            true,
		Name:             name,
		OwnerKey:         entry.OwnerKey,
		OnionAddress:     onion,
		Permanent:        permanent,
		ExpirationHeight: expiration,
		RemainingBlocks:  remaining,
		Finalized:        finalized(entry, height),
		SourceTxIDs:      entry.SourceTxIDs,
	}, 0, nil
}

type statusResponse struct {
	Network       string `json:"network"`
	Ready         bool   `json:"ready"`
	Height        uint64 `json:"height"`
	DurableHeight uint64 `json:"durable_height"`
}

// handleStatus reports whether the indexer has finished its first scan and
// the chain height its answers reflect.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/status" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	s.mu.RLock()
	out := statusResponse{
		Network:       xns.NetworkName(s.cfg.Stagenet),
		Ready:         s.ready,
		Height:        s.state.Height,
		DurableHeight: s.state.DurableHeight,
	}
	s.mu.RUnlock()
	writeJSON(w, out)
}

func (s *Server) handleName(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/names/" || !strings.HasPrefix(r.URL.Path, "/names/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if len(r.URL.Query()) != 0 {
		writeError(w, http.StatusBadRequest, "query parameters are not supported on this endpoint")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/names/")
	if strings.Contains(name, "/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err := xns.ValidName(name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	entry, height, ready, err := s.nameEntry(name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "name not found")
			return
		}
		log.Printf("name %s: %v", name, err)
		writeError(w, http.StatusInternalServerError, "indexer storage error")
		return
	}
	if !ready {
		writeError(w, http.StatusServiceUnavailable, "indexer is synchronizing")
		return
	}
	writeJSON(w, nameView(entry, height))
}

func (s *Server) handleNames(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/names" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if !allowQuery(r, "q", "owner_key", "limit", "offset") {
		writeError(w, http.StatusBadRequest, "unsupported query parameter")
		return
	}
	limit, offset, err := page(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter := store.NameFilter{
		Query:    strings.TrimSpace(r.URL.Query().Get("q")),
		OwnerKey: strings.TrimSpace(r.URL.Query().Get("owner_key")),
	}
	if err := validNameQuery(filter.Query); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if filter.OwnerKey != "" {
		if _, err := xns.DecodeOwnerKey(filter.OwnerKey); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	s.mu.RLock()
	ready := s.ready
	height := s.state.Height
	overlay := make(map[string]xns.Entry, len(s.state.OverlayNames))
	for name, entry := range s.state.OverlayNames {
		overlay[name] = entry
	}
	s.mu.RUnlock()
	if !ready {
		writeError(w, http.StatusServiceUnavailable, "indexer is synchronizing")
		return
	}
	entries, err := s.db.ListNames(filter)
	if err != nil {
		log.Printf("names list: %v", err)
		writeError(w, http.StatusInternalServerError, "indexer storage error")
		return
	}
	byName := make(map[string]xns.Entry, len(entries)+len(overlay))
	for _, entry := range entries {
		byName[entry.Name] = entry
	}
	for name, entry := range overlay {
		if nameMatches(entry, filter) {
			byName[name] = entry
		}
	}
	entries = entries[:0]
	for _, entry := range byName {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
	items := pageSlice(entries, limit, offset)
	out := make([]nameResponse, 0, len(items))
	for _, entry := range items {
		out = append(out, nameView(entry, height))
	}
	writeJSON(w, listResponse[nameResponse]{
		Limit:  limit,
		Offset: offset,
		Count:  len(out),
		Items:  out,
	})
}

func (s *Server) handleEvent(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/events/" || !strings.HasPrefix(r.URL.Path, "/events/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if len(r.URL.Query()) != 0 {
		writeError(w, http.StatusBadRequest, "query parameters are not supported on this endpoint")
		return
	}
	txid := strings.TrimPrefix(r.URL.Path, "/events/")
	if strings.Contains(txid, "/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err := validTxID(txid); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.RLock()
	ready := s.ready
	event, overlay := s.state.OverlayEventByTxID[txid]
	s.mu.RUnlock()
	if !ready {
		writeError(w, http.StatusServiceUnavailable, "indexer is synchronizing")
		return
	}
	if !overlay {
		var err error
		event, err = s.db.LookupEvent(txid)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event not found")
			return
		}
		if err != nil {
			log.Printf("event %s: %v", txid, err)
			writeError(w, http.StatusInternalServerError, "indexer storage error")
			return
		}
	}
	writeJSON(w, event)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/events" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if !allowQuery(r, "name", "owner_key", "action", "reason", "height_min", "height_max", "limit", "offset") {
		writeError(w, http.StatusBadRequest, "unsupported query parameter")
		return
	}
	limit, offset, err := page(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter, err := eventFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.RLock()
	ready := s.ready
	overlay := append([]xns.Event(nil), s.state.OverlayEvents...)
	s.mu.RUnlock()
	if !ready {
		writeError(w, http.StatusServiceUnavailable, "indexer is synchronizing")
		return
	}
	events, err := s.db.ListEvents(filter)
	if err != nil {
		log.Printf("events list: %v", err)
		writeError(w, http.StatusInternalServerError, "indexer storage error")
		return
	}
	seen := make(map[string]bool, len(events)+len(overlay))
	for _, event := range events {
		seen[event.TxID] = true
	}
	for _, event := range overlay {
		if !seen[event.TxID] && eventMatches(event, filter) {
			events = append(events, event)
		}
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].Height != events[j].Height {
			return events[i].Height > events[j].Height
		}
		return events[i].TxID > events[j].TxID
	})
	items := pageSlice(events, limit, offset)
	writeJSON(w, listResponse[xns.Event]{
		Limit:  limit,
		Offset: offset,
		Count:  len(items),
		Items:  items,
	})
}

func (s *Server) nameEntry(name string) (xns.Entry, uint64, bool, error) {
	s.mu.RLock()
	ready := s.ready
	height := s.state.Height
	entry, overlay := s.state.OverlayNames[name]
	s.mu.RUnlock()
	if !ready {
		return xns.Entry{}, height, false, nil
	}
	if overlay {
		return entry, height, true, nil
	}
	entry, err := s.db.LookupName(name)
	return entry, height, true, err
}

// expiryView hides the PermanentHeight sentinel from API responses: a
// permanent name reports permanent=true and no expiration height. It still
// reports remaining blocks up to the sentinel, because XNS clients such as
// xns-resolver treat remaining_blocks=0 as "not found".
func expiryView(entry xns.Entry, height uint64) (expiration, remaining uint64, permanent bool) {
	if entry.ExpirationHeight == xns.PermanentHeight {
		return 0, xns.PermanentHeight - height, true
	}
	if entry.ExpirationHeight > height {
		remaining = entry.ExpirationHeight - height
	}
	return entry.ExpirationHeight, remaining, false
}

func nameView(entry xns.Entry, height uint64) nameResponse {
	active := entry.ExpirationHeight > height
	expiration, remaining, permanent := expiryView(entry, height)
	return nameResponse{
		Name:             entry.Name,
		OwnerKey:         entry.OwnerKey,
		Permanent:        permanent,
		ExpirationHeight: expiration,
		FirstClaimHeight: entry.FirstClaimHeight,
		LastUpdateHeight: entry.LastUpdateHeight,
		RemainingBlocks:  remaining,
		Active:           active,
		Finalized:        finalized(entry, height),
		SourceTxIDs:      entry.SourceTxIDs,
	}
}

func finalized(entry xns.Entry, height uint64) bool {
	return height >= entry.LastUpdateHeight+10
}

func allowQuery(r *http.Request, names ...string) bool {
	allowed := make(map[string]bool, len(names))
	for _, name := range names {
		allowed[name] = true
	}
	for name := range r.URL.Query() {
		if !allowed[name] {
			return false
		}
	}
	return true
}

func page(r *http.Request) (int, int, error) {
	limit, err := queryInt(r, "limit", 50)
	if err != nil {
		return 0, 0, err
	}
	if limit < 1 {
		return 0, 0, fmt.Errorf("limit must be at least 1")
	}
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		return 0, 0, err
	}
	if offset < 0 {
		return 0, 0, fmt.Errorf("offset must be at least 0")
	}
	return limit, offset, nil
}

func queryInt(r *http.Request, name string, fallback int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	return value, nil
}

func pageSlice[T any](items []T, limit, offset int) []T {
	if offset >= len(items) {
		return []T{}
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end]
}

func validNameQuery(q string) error {
	if q == "" {
		return nil
	}
	if len(q) > xns.NameSize {
		return fmt.Errorf("q must be at most %d bytes", xns.NameSize)
	}
	for i := 0; i < len(q); i++ {
		c := q[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return fmt.Errorf("q may only contain lowercase a-z, 0-9, and -")
		}
	}
	return nil
}

func nameMatches(entry xns.Entry, filter store.NameFilter) bool {
	if filter.Query != "" && !strings.Contains(entry.Name, filter.Query) {
		return false
	}
	if filter.OwnerKey != "" && entry.OwnerKey != filter.OwnerKey {
		return false
	}
	return true
}

func eventFilter(r *http.Request) (store.EventFilter, error) {
	filter := store.EventFilter{
		Name:     strings.TrimSpace(r.URL.Query().Get("name")),
		OwnerKey: strings.TrimSpace(r.URL.Query().Get("owner_key")),
		Action:   strings.TrimSpace(r.URL.Query().Get("action")),
		Reason:   strings.TrimSpace(r.URL.Query().Get("reason")),
	}
	if filter.Name != "" {
		if err := xns.ValidName(filter.Name); err != nil {
			return store.EventFilter{}, err
		}
	}
	if filter.OwnerKey != "" {
		if _, err := xns.DecodeOwnerKey(filter.OwnerKey); err != nil {
			return store.EventFilter{}, err
		}
	}
	if filter.Action != "" && filter.Action != "claimed" && filter.Action != "renewed" && filter.Action != "ignored" {
		return store.EventFilter{}, fmt.Errorf("action must be claimed, renewed, or ignored")
	}
	if filter.Reason != "" && !validReason(filter.Reason) {
		return store.EventFilter{}, fmt.Errorf("unsupported reason")
	}
	heightMin, err := queryUint(r, "height_min")
	if err != nil {
		return store.EventFilter{}, err
	}
	heightMax, err := queryUint(r, "height_max")
	if err != nil {
		return store.EventFilter{}, err
	}
	if heightMax != 0 && heightMin > heightMax {
		return store.EventFilter{}, fmt.Errorf("height_min must be less than or equal to height_max")
	}
	filter.HeightMin = heightMin
	filter.HeightMax = heightMax
	return filter, nil
}

func queryUint(r *http.Request, name string) (uint64, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an unsigned integer", name)
	}
	return value, nil
}

func validReason(reason string) bool {
	switch reason {
	case xns.ReasonInvalidAmount,
		xns.ReasonInvalidName,
		xns.ReasonInvalidOwner,
		xns.ReasonInvalidPayload,
		xns.ReasonActiveForDifferentOwner:
		return true
	default:
		return false
	}
}

func eventMatches(event xns.Event, filter store.EventFilter) bool {
	if filter.Name != "" && event.Name != filter.Name {
		return false
	}
	if filter.OwnerKey != "" && event.OwnerKey != filter.OwnerKey {
		return false
	}
	if filter.Action != "" && event.Action != filter.Action {
		return false
	}
	if filter.Reason != "" && event.Reason != filter.Reason {
		return false
	}
	if filter.HeightMin != 0 && event.Height < filter.HeightMin {
		return false
	}
	if filter.HeightMax != 0 && event.Height > filter.HeightMax {
		return false
	}
	return true
}

func validTxID(txid string) error {
	if len(txid) != 64 {
		return fmt.Errorf("txid must be 32 bytes as hex")
	}
	if _, err := hex.DecodeString(txid); err != nil {
		return fmt.Errorf("txid must be hex")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeJSON(w, map[string]string{"error": msg})
}
