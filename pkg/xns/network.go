package xns

const (
	MainnetAddressPrefix  = uint64(18)
	StagenetAddressPrefix = uint64(24)
	TestnetAddressPrefix  = uint64(53)

	MainnetProtocolRestoreHeight  = uint64(3690551)
	StagenetProtocolRestoreHeight = uint64(2135563)
	TestnetProtocolRestoreHeight  = uint64(3018160)
)

// protocolKeys are the public inputs of an MNS protocol wallet. The spend key
// is Monero's hash_to_ec of SpendInput, so nobody knows its private scalar and
// the funds are burned. The view secret is public on purpose, so anyone can
// scan the wallet.
//
// The values were found with tools/vanity so that every address reads
// "<net><any>MNS...MNS": SpendInput is the first "MNS-<n>" whose address has
// MNS after its first two characters, and ViewSecret is a random view key
// that makes the address end in MNS.
type protocolKeys struct {
	SpendInput string
	ViewSecret string
}

var networkKeys = map[uint64]protocolKeys{
	MainnetAddressPrefix: {
		SpendInput: "MNS-30720",
		ViewSecret: "2dbfab60c643b81db7f1096c901e47eaa867bcd99a9ff866b49a6ec5d2faf00e",
	},
	StagenetAddressPrefix: {
		SpendInput: "MNS-137235",
		ViewSecret: "b6260f6f222698c0616fb48fc2381497101680df8fb037ee91787ef5af2f7c07",
	},
	TestnetAddressPrefix: {
		SpendInput: "MNS-93531",
		ViewSecret: "ef1152eec7be091ae8fa7ebec50d7dcb750bd046485b5e0ebc57e083838f750b",
	},
}

func keysFor(prefix uint64) protocolKeys {
	k, ok := networkKeys[prefix]
	if !ok {
		panic("no MNS protocol keys for address prefix")
	}
	return k
}

func networkPrefix(stagenet bool) uint64 {
	if stagenet {
		return StagenetAddressPrefix
	}
	return MainnetAddressPrefix
}

// ProtocolViewSecret returns the public view secret of the protocol wallet.
func ProtocolViewSecret(stagenet bool) string {
	return keysFor(networkPrefix(stagenet)).ViewSecret
}

func ProtocolAddress(stagenet bool) string {
	addr, err := deriveProtocolAddress(networkPrefix(stagenet))
	if err != nil {
		panic(err)
	}
	return addr
}

func TestnetProtocolAddress() string {
	addr, err := deriveProtocolAddress(TestnetAddressPrefix)
	if err != nil {
		panic(err)
	}
	return addr
}

func ProtocolRestoreHeight(stagenet bool) uint64 {
	if stagenet {
		return StagenetProtocolRestoreHeight
	}
	return MainnetProtocolRestoreHeight
}

func NetworkName(stagenet bool) string {
	if stagenet {
		return "stagenet"
	}
	return "mainnet"
}
