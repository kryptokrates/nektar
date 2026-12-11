package clearance

// Credential is an authority-signed BabyJubjub EdDSA clearance certificate usable inside AnchoredMembershipAndClearanceCircuit.
type Credential struct {
	AuthorityPubHex string `json:"authorityPubHex"` // 32-byte compressed BabyJubjub pubkey hex
	HolderPubHex    string `json:"holderPubHex"`    // 32-byte compressed BabyJubjub pubkey hex
	HolderPubXHex   string `json:"holderPubXHex"`
	HolderPubYHex   string `json:"holderPubYHex"`
	ShardScope      string `json:"shardScope"`
	Level           uint8  `json:"level"`
	ExpiryUnix      uint64 `json:"expiryUnix"`
	SigHex          string `json:"sigHex"` // 64-byte BabyJubjub EdDSA signature hex
}
