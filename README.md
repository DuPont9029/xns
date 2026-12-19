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

The protocol wallet is derived from `"MNS"` instead of `"XNS"`, so the MNS
registry is separate from XNS: claims made on one never appear in the other,
and payments to the XNS address are not seen by an MNS indexer. The MNS
protocol addresses are:

- mainnet: `49U1Cjvab1f4YA4fNh4CEP63b5i31tjYoiS7fRcSUKeWa1x1KWufPp6b4W3FbyKCFMWN9rT5EUjzTaNBgS6NCeNj544dRrk`
- stagenet: `59g3HaqYEcm4YA4fNh4CEP63b5i31tjYoiS7fRcSUKeWa1x1KWufPp6b4W3FbyKCFMWN9rT5EUjzTaNBgS6NCeNj52yhCNe`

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
