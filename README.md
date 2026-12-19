<div align="center">
  <a href="https://xns.rocks">
    <img src="assets/xns-logo.svg" width="340" alt="XNS - eXile Name System">
  </a>

  [Website](https://xns.rocks) ·
  [Documentation](https://xns.rocks/docs) ·
  [indeXer](https://indexer.xns.rocks) ·
  [Donate](https://xns.rocks/donate)
</div>

## XNS

XNS is the eXile Name System, the name system for the exile. Built on Monero,
it is uncensorable, unstoppable, unsquattable and unseizable.

It is the alternative to DNS and other name systems for the free men. Unlike
other alternatives, XNS does not invent yet another blockchain, token or
consensus. It is purely built on Monero and makes it the only source of truth.

## One-time payment fork

This fork replaces XNS yearly payments with a single, one-time payment.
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

The protocol wallet is derived from `"XNS+"` instead of `"XNS"`, so this
registry is separate from upstream XNS: claims made on one never appear in
the other. Payments to the upstream XNS address are not seen by this
indeXer. The protocol addresses of this fork are:

- mainnet: `45nXRoLM4ukRJpuL9J1r7pb4vFjrQppzQBZa7hvHAdaBZ1jyEfzhkCzb4W3FbyKCFMWN9rT5EUjzTaNBgS6NCeNj4xX3dVw`
- stagenet: `55zZWeFJiWrRJpuL9J1r7pb4vFjrQppzQBZa7hvHAdaBZ1jyEfzhkCzb4W3FbyKCFMWN9rT5EUjzTaNBgS6NCeNj53Yviiu`

`xns claim` sends to them automatically; derive them yourself rather than
trusting copied strings.

## Repository

This is the canonical Go implementation of XNS. It builds a single `xns`
binary with three commands:

- `xns claim` buys a name with a one-time payment.
- `xns indexer` reconstructs the registry and serves the lookup API.
- `xns lookup` resolves a name through an indeXer.

The protocol implementation is also available as Go packages under `pkg/`.
Protocol details and complete usage guides belong in the
[documentation](https://xns.rocks/docs).

## Build

XNS requires Go and `monero-wallet-rpc`.

```sh
git clone https://github.com/exilens/xns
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

Run an indeXer:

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
