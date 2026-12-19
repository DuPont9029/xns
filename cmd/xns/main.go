package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/exilens/xns/pkg/claim"
	"github.com/exilens/xns/pkg/indexer"
	"github.com/exilens/xns/pkg/lookup"
	"github.com/exilens/xns/pkg/proxy"
	"github.com/spf13/pflag"
)

func main() {
	log.SetFlags(0)
	log.SetOutput(os.Stderr)
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "claim":
		err = runClaim(os.Args[2:])
	case "lookup":
		err = runLookup(os.Args[2:])
	case "indexer":
		err = runIndexer(os.Args[2:])
	case "proxy":
		err = runProxy(os.Args[2:])
	case "-h", "--help":
		usage(os.Stderr)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		usage(os.Stderr)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func usage(out *os.File) {
	fmt.Fprintln(out, "Usage:")
	fmt.Fprintln(out, "  xns <command> [options]")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Commands:")
	fmt.Fprintln(out, "  claim    create a Monero transaction that buys an MNS name once, forever")
	fmt.Fprintln(out, "  lookup   resolve an MNS name through an indexer")
	fmt.Fprintln(out, "  indexer  scan the protocol wallet and serve MNS lookup data")
	fmt.Fprintln(out, "  proxy    local SOCKS5 proxy that opens NAME.mns in a browser through Tor")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Run 'xns <command> --help' for command options.")
}

func runClaim(args []string) error {
	cfg := claim.Config{}
	fs := claimFlags(&cfg)
	if err := parseFlags(fs, args); err != nil {
		if err == pflag.ErrHelp {
			return nil
		}
		return err
	}
	if err := requireFlags(fs, "wallet-file", "wallet-password", "name", "owner", "node"); err != nil {
		fs.Usage()
		return err
	}
	cfg.WalletPasswordSet = true
	out, err := claim.Run(cfg)
	if err != nil {
		return err
	}
	return claim.PrintJSON(out)
}

func runLookup(args []string) error {
	cfg := lookup.Config{}
	fs := lookupFlags(&cfg)
	if err := parseFlags(fs, args); err != nil {
		if err == pflag.ErrHelp {
			return nil
		}
		return err
	}
	if err := requireFlags(fs, "indexer"); err != nil {
		fs.Usage()
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return fmt.Errorf("lookup needs exactly one name")
	}
	cfg.Name = fs.Arg(0)
	out, err := lookup.Run(cfg)
	if err != nil {
		return err
	}
	return lookup.PrintJSON(out)
}

func runIndexer(args []string) error {
	cfg := indexer.Config{}
	fs := indexerFlags(&cfg)
	if err := parseFlags(fs, args); err != nil {
		if err == pflag.ErrHelp {
			return nil
		}
		return err
	}
	if err := requireFlags(fs, "node", "listen", "data-dir"); err != nil {
		fs.Usage()
		return err
	}
	return indexer.Run(cfg)
}

func runProxy(args []string) error {
	cfg := proxy.Config{}
	fs := proxyFlags(&cfg)
	if err := parseFlags(fs, args); err != nil {
		if err == pflag.ErrHelp {
			return nil
		}
		return err
	}
	if err := requireFlags(fs, "indexer"); err != nil {
		fs.Usage()
		return err
	}
	return proxy.Run(cfg)
}

func proxyFlags(cfg *proxy.Config) *pflag.FlagSet {
	fs := newFlagSet("proxy", "xns proxy --indexer URL [--listen ADDR] [--tor ADDR]")
	fs.StringVar(&cfg.Indexer, "indexer", "", "MNS indexer URL")
	fs.StringVar(&cfg.Listen, "listen", "127.0.0.1:9055", "SOCKS5 address for the browser")
	fs.StringVar(&cfg.Tor, "tor", "127.0.0.1:9050", "Tor SOCKS5 address (Tor Browser uses 127.0.0.1:9150)")
	return fs
}

func claimFlags(cfg *claim.Config) *pflag.FlagSet {
	fs := newFlagSet("claim", "xns claim --mainnet --wallet-file PATH --wallet-password PASS --name NAME --owner OWNER_KEY --node URL")
	fs.BoolVar(&cfg.Mainnet, "mainnet", false, "use mainnet")
	fs.BoolVar(&cfg.Stagenet, "stagenet", false, "use stagenet")
	fs.StringVar(&cfg.WalletFile, "wallet-file", "", "Monero wallet file")
	fs.StringVar(&cfg.WalletPassword, "wallet-password", "", "Monero wallet password")
	fs.StringVar(&cfg.Name, "name", "", "MNS name")
	fs.StringVar(&cfg.Owner, "owner", "", "32-byte Ed25519 owner public key as hex")
	fs.StringVar(&cfg.Node, "node", "", "Monero daemon RPC URL")
	return fs
}

func lookupFlags(cfg *lookup.Config) *pflag.FlagSet {
	fs := newFlagSet("lookup", "xns lookup --indexer URL NAME")
	fs.StringVar(&cfg.Indexer, "indexer", "", "indexer URL")
	return fs
}

func indexerFlags(cfg *indexer.Config) *pflag.FlagSet {
	fs := newFlagSet("indexer", "xns indexer --mainnet --node URL --listen ADDR --data-dir DIR")
	fs.BoolVar(&cfg.Mainnet, "mainnet", false, "use mainnet")
	fs.BoolVar(&cfg.Stagenet, "stagenet", false, "use stagenet")
	fs.StringVar(&cfg.Node, "node", "", "Monero daemon RPC URL")
	fs.StringVar(&cfg.Listen, "listen", "", "HTTP listen address")
	fs.StringVar(&cfg.DataDir, "data-dir", "", "state directory")
	fs.StringArrayVar(&cfg.Peers, "peer", nil, "other MNS indexer URL to compare answers with (repeatable)")
	return fs
}

func newFlagSet(name, use string) *pflag.FlagSet {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.SortFlags = false
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage:")
		fmt.Fprintf(os.Stderr, "  %s\n\n", use)
		fmt.Fprintln(os.Stderr, "Options:")
		fs.PrintDefaults()
	}
	return fs
}

func parseFlags(fs *pflag.FlagSet, args []string) error {
	return fs.Parse(normalizeLongFlags(fs, args))
}

func normalizeLongFlags(fs *pflag.FlagSet, args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i, arg := range out {
		if !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") || len(arg) < 3 {
			continue
		}
		name := strings.TrimPrefix(arg, "-")
		if before, _, ok := strings.Cut(name, "="); ok {
			name = before
		}
		if fs.Lookup(name) != nil {
			out[i] = "-" + arg
		}
	}
	return out
}

func requireFlags(fs *pflag.FlagSet, names ...string) error {
	set := make(map[string]bool)
	fs.Visit(func(f *pflag.Flag) {
		set[f.Name] = true
	})
	for _, name := range names {
		if !set[name] {
			return fmt.Errorf("--%s is required", name)
		}
	}
	return nil
}
