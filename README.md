# MNS

MNS is a Monero-native name system with a one-time payment. It is a fork of
[XNS](https://github.com/exilens/xns), the eXile Name System: like XNS it has
no blockchain, token or consensus of its own and uses Monero as its only
source of truth. Unlike XNS, a name is bought once and never expires.

## One-time payment

A name belongs forever to the first valid claim that pays its price, and
every later claim for it is ignored. There are no renewals and no expiry.

The price depends only on the length of the name; any amount at or above
the price is accepted, and the whole amount is burned:

| Name length | Price    |
|-------------|----------|
| 1-3 bytes   | 10 XMR   |
| 4-5 bytes   | 1 XMR    |
| 6-8 bytes   | 0.1 XMR  |
| 9+ bytes    | 0.02 XMR |

The MNS protocol wallets are separate from XNS: claims made on one never
appear in the other, and payments to the XNS address are not seen by an MNS
indexer. The addresses are:

- mainnet: `4AMNSx4H2N74MiW3qtdqsfComppBa722rQnsVrd5A5h2JsTpQxY4Qs44tf4cZJTcTS4muCfBScf6vcueyscAiA1B2agqMNS`
- stagenet: `56MNSsTNXariHr1wPx9GWWTL4sEUkPb83ix4qw7gaDncg2D7ogVzsERLn52rdkhpoL4GW2MNpmUwWG8wGYwMWb5HG4uUMNS`

Nobody can spend from them. Each spend key is Monero's `hash_to_ec` of a
public string (`MNS-30720` on mainnet, `MNS-137235` on stagenet), so no one
knows its private key and every payment is burned. The view keys are public
so anyone can scan the wallets; they are in `pkg/xns/network.go`.

The addresses read `MNS` at both ends. `tools/vanity` found them: the spend
string is the first `MNS-<n>` that puts `MNS` after the first two characters
(the first two are fixed by the network), and the view key is a random key
that makes the address end in `MNS`. `go test ./pkg/xns` checks that no
smaller counter works.

`xns claim` sends to them automatically; derive them yourself rather than
trusting copied strings.

## Lookup page

Every indexer serves a lookup page at its root URL, so anyone can look up an
MNS name from a browser without installing anything: open the indexer's
address, type a name, and see whether it is available (with its price) or
who owns it, its `.onion` address and the Monero transaction that claimed
it. Opening the site itself needs Tor Browser.

The page talks only to the indexer that serves it; the API sends no CORS
headers. To show whether independent indexers agree, the operator lists
them with `--peer`, and the indexer asks them itself:

```sh
./xns indexer --mainnet --node <monero-node-url> --listen <listen-address> \
  --data-dir <data-directory> \
  --peer https://mns.example.org --peer https://mns.example.net
```

The page then shows each indexer's answer and warns when they disagree.
`/compare?name=NAME` returns the same data as JSON. `deploy/` has a systemd
unit and a Caddyfile for running a public indexer behind HTTPS.

## Website

The public lookup site, https://dupont9029.github.io/xns/, needs no server.
Every 30 minutes the `Registry site` GitHub Actions workflow runs an
indexer on mainnet against a public Monero node, keeping its state in the
Actions cache so each run only scans new blocks. `tools/sitegen` then writes
the registry as `registry.json`, a search page that reads it, and one page
per name at `n/NAME/`, and the workflow publishes them to GitHub Pages.

Newly claimed names appear at the next rebuild. Set the repository
variables `MNS_NODE`, `MNS_NETWORK` and `MNS_PEERS` to change the Monero
node, the network, or the indexers the site compares with. The output is
plain files, so it can be mirrored on any static host or onion service.

Pushing a `v*` tag builds `xns` for Linux, macOS and Windows and attaches
the binaries to a GitHub release.

## Repository

This is the Go implementation of MNS. It builds a single `xns`
binary with four commands:

- `xns claim` buys a name with a one-time payment.
- `xns indexer` reconstructs the registry and serves the lookup API.
- `xns lookup` resolves a name through an indexer.
- `xns proxy` opens `NAME.mns` in a browser through Tor.

The protocol implementation is also available as Go packages under `pkg/`.
Apart from the payment rules above, the protocol follows the
[XNS documentation](https://xns.rocks/docs).

## Build

MNS requires Go and `monero-wallet-rpc`.

```sh
git clone https://github.com/DuPont9029/xns
cd xns
go build -o xns ./cmd/xns
```

## Run

Buy a name (one-time payment, never expires):

```sh
./xns claim \
  --mainnet \
  --wallet-file <wallet-file> \
  --wallet-password <wallet-password> \
  --name <name> \
  --owner <64-hex-ed25519-public-key> \
  --node <monero-node-url>
```

Run an indexer:

```sh
./xns indexer \
  --mainnet \
  --node <monero-node-url> \
  --listen <listen-address> \
  --data-dir <data-directory>
```

Resolve a name:

```sh
./xns lookup \
  --indexer <xns-indexer-url> \
  <name>
```

Open MNS names in a browser:

```sh
./xns proxy --indexer <mns-indexer-url>
```

The proxy listens on `socks5://127.0.0.1:9055`. Set the browser to use it as
a SOCKS5 proxy with DNS through the proxy (Firefox: "Proxy DNS when using
SOCKS v5"; Chrome: `--proxy-server=socks5://127.0.0.1:9055`), then open
`http://NAME.mns/`. A name's owner key is the identity key of a Tor v3 onion
service, so the proxy turns `NAME.mns` into that `.onion` address and
connects through Tor. Labels to the left, as in `www.NAME.mns`, reach the
service in the HTTP Host header. Every other host also goes through Tor.
It needs a running Tor: `--tor` defaults to `127.0.0.1:9050`; use
`127.0.0.1:9150` for the Tor started by Tor Browser.

Use `--stagenet` instead of `--mainnet` when operating on stagenet.
