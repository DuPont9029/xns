// Command vanity searches for MNS protocol keys whose address looks like
// "<net><any>MNS...MNS".
//
// The spend key stays unspendable: it is always Monero's hash_to_ec of a
// public string, so nobody knows its private scalar. The prefix is found by
// trying the strings "MNS-0", "MNS-1", ... in order and keeping the first that
// matches, so anyone can check that no smaller counter works. The suffix is
// then found by trying random view secrets; the view secret is published
// anyway, so choosing it freely costs nothing.
//
// Usage: go run ./tools/vanity -prefix 18   (mainnet; 24 stagenet, 53 testnet)
package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"filippo.io/edwards25519"
	p2address "git.gammaspectra.live/P2Pool/consensus/v5/monero/address"
	p2crypto "git.gammaspectra.live/P2Pool/consensus/v5/monero/crypto"
	"git.gammaspectra.live/P2Pool/consensus/v5/monero/crypto/curve25519"
)

func main() {
	prefix := flag.Uint64("prefix", 18, "Monero address prefix: 18 mainnet, 24 stagenet, 53 testnet")
	word := flag.String("word", "MNS", "text wanted after the first two characters and at the end")
	flag.Parse()

	workers := runtime.NumCPU()
	counter, spend := findSpend(uint8(*prefix), *word, workers)
	input := fmt.Sprintf("%s-%d", *word, counter)
	log.Printf("spend input %q", input)

	viewSecret, addr := findView(uint8(*prefix), *word, spend, workers)
	fmt.Printf("prefix=%d\nspend_input=%s\nview_secret=%s\naddress=%s\n", *prefix, input, viewSecret, addr)
}

func spendKey(input string) curve25519.PublicKeyBytes {
	var out curve25519.PublicKeyBytes
	copy(out[:], p2crypto.BiasedHashToPoint(new(curve25519.ConstantTimePublicKey), []byte(input)).Bytes())
	return out
}

func address(prefix uint8, spend, view curve25519.PublicKeyBytes) string {
	return string(p2address.FromRawAddress(prefix, spend, view).ToBase58())
}

// findSpend returns the smallest counter n such that the address made from
// hash_to_ec("<word>-n") has word right after its first two characters.
// Those characters depend only on the prefix and the spend key.
func findSpend(prefix uint8, word string, workers int) (uint64, curve25519.PublicKeyBytes) {
	var zero curve25519.PublicKeyBytes
	const batch = 4096
	var next atomic.Uint64
	var mu sync.Mutex
	best := ^uint64(0)
	var bestKey curve25519.PublicKeyBytes
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				start := next.Add(batch) - batch
				mu.Lock()
				done := start > best
				mu.Unlock()
				if done {
					return
				}
				for n := start; n < start+batch; n++ {
					key := spendKey(fmt.Sprintf("%s-%d", word, n))
					if strings.HasPrefix(address(prefix, key, zero)[2:], word) {
						mu.Lock()
						if n < best {
							best, bestKey = n, key
						}
						mu.Unlock()
						break
					}
				}
			}
		}()
	}
	wg.Wait()
	return best, bestKey
}

// findView returns a random canonical view secret whose address, with the
// given spend key, ends in word.
func findView(prefix uint8, word string, spend curve25519.PublicKeyBytes, workers int) (string, string) {
	type result struct{ secret, addr string }
	found := make(chan result, workers)
	var stop atomic.Bool
	for range workers {
		go func() {
			var seed [64]byte
			for !stop.Load() {
				if _, err := rand.Read(seed[:]); err != nil {
					log.Fatal(err)
				}
				s, err := new(edwards25519.Scalar).SetUniformBytes(seed[:])
				if err != nil {
					log.Fatal(err)
				}
				var view curve25519.PublicKeyBytes
				copy(view[:], new(edwards25519.Point).ScalarBaseMult(s).Bytes())
				if a := address(prefix, spend, view); strings.HasSuffix(a, word) {
					stop.Store(true)
					found <- result{hex.EncodeToString(s.Bytes()), a}
					return
				}
			}
		}()
	}
	r := <-found
	return r.secret, r.addr
}
