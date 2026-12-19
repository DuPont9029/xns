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

## Repository

This is the Go implementation of MNS. It builds a single `xns`
binary with three commands:

- `xns claim` buys a name with a one-time payment.
- `xns indexer` reconstructs the registry and serves the lookup API.
- `xns lookup` resolves a name through an indexer.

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

Use `--stagenet` instead of `--mainnet` when operating on stagenet.
