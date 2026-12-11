package zk

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
)

const (
	CircuitBlindSaleCompact      = "blind_sale_compact_v1"
	CircuitBlindSaleVolumetric   = "blind_sale_volumetric_v1"
	CircuitMembershipClearance   = "membership_clearance_v1"
	CircuitMembershipClearanceV2 = "membership_clearance_v2"
	CircuitPrivateDerivation     = "private_derivation_v1"
	CircuitPrivateDerivationV2   = "private_derivation_v2"
	CircuitOnChainVerdict        = "onchain_verdict_v1"

	// SchemePLONKBN254 identifies Gear 1 universal-SRS BN254 PLONK proofs.
	SchemePLONKBN254 = "plonk-bn254-v1"
	// SchemeGroth16BN254 identifies Gear 2 frozen BN254 Groth16 proofs verified by BSV miners.
	SchemeGroth16BN254 = "groth16-bn254-v1"

	// DefaultUniversalSRSFile is the cached canonical KZG SRS filename under <dataDir>/zk/.
	DefaultUniversalSRSFile = "bn254_kzg_universal.srs"
	// MaxSRSBytes caps downloaded SRS files (64 MiB).
	MaxSRSBytes = 64 << 20
)

var (
	// ErrUnknownCircuit indicates an unrecognized circuit identifier.
	ErrUnknownCircuit = errors.New("zk: unknown circuit id")
	// ErrMainnetDevGroth16VK refuses non-ceremony Groth16 keys on BSV mainnet.
	ErrMainnetDevGroth16VK = errors.New("zk: dev Groth16 verifying key is forbidden on mainnet; run `nektar zk ceremony` first")
	// ErrZKExperimentalDisabled fails closed when Gear 1 (PLONK) & Gear 2 (Groth16) experimental ZK is disabled.
	ErrZKExperimentalDisabled = errors.New("zk: experimental Gear 1 (PLONK) & Gear 2 (Groth16) ZK is disabled by default — rebuild with `-tags zk` and opt in via --enable-zk, NEKTAR_ENABLE_ZK=1, or Settings -> Experimental ZK")
	// ErrMainnetDevSRSDisallowed refuses non-ceremony synthetic SRS on BSV Mainnet fail-closed.
	ErrMainnetDevSRSDisallowed = errors.New("zk: synthetic/dev SRS is forbidden on BSV mainnet; set NEKTAR_ZK_SRS_PATH or run `nektar zk init` with a verified universal SRS")
	// ErrSRSChecksumMismatch refuses any SRS whose SHA-256 fails the pinned digest.
	ErrSRSChecksumMismatch = errors.New("zk: universal SRS SHA-256 checksum mismatch")
)

// ProofEnvelope is the canonical self-describing ZK artifact carried in OfferAd, /v1/zkproof/{commit}, and receipts.
type ProofEnvelope struct {
	CircuitID       string   `json:"circuitId"`
	Scheme          string   `json:"scheme"` // plonk-bn254-v1 | groth16-bn254-v1
	ProofBytes      []byte   `json:"proofBytes"`
	PublicInputsHex []string `json:"publicInputsHex"` // canonical 64-char BN254 Fr hex elements in exact circuit order
	CommitHex       string   `json:"commitHex"`       // 32B SHA-256 commitment over canonical envelope
	SRSProvenance   string   `json:"srsProvenance,omitempty"`
	ProveDurationMs int64    `json:"proveDurationMs,omitempty"`
}

// ComputeProofCommit computes the canonical 32-byte SHA-256 commit hex of a ProofEnvelope (binding circuitID, scheme, proof, and public inputs).
func ComputeProofCommit(circuitID, scheme string, proofBytes []byte, pubHex []string) string {
	h := sha256.New()
	h.Write([]byte("nektar:zk:proof-commit:v1\x00"))
	h.Write([]byte(circuitID))
	h.Write([]byte{0})
	h.Write([]byte(scheme))
	h.Write([]byte{0})
	h.Write(proofBytes)
	h.Write([]byte{0})
	for _, p := range pubHex {
		h.Write([]byte(strings.ToLower(strings.TrimSpace(p))))
		h.Write([]byte{','})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ComputePublicInputsHash computes a deterministic 32-byte SHA-256 hex digest over canonical public input hex strings.
func ComputePublicInputsHash(pubHex []string) string {
	h := sha256.New()
	h.Write([]byte("nektar:zk:pubinputs:v1\x00"))
	for _, s := range pubHex {
		h.Write([]byte(s))
		h.Write([]byte{','})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RunarG1JSON is a G1 point in Rúnar SP1/bn254witness vk.json decimal format.
type RunarG1JSON struct {
	X string `json:"x"`
	Y string `json:"y"`
}

// RunarG2JSON is a G2 point in Rúnar SP1/bn254witness vk.json decimal format (real, imag order).
type RunarG2JSON struct {
	X0 string `json:"x0"`
	X1 string `json:"x1"`
	Y0 string `json:"y0"`
	Y1 string `json:"y1"`
}

// RunarGroth16VKJSON matches the exact JSON schema accepted by Rúnar's `--groth16-wa-vk` / `bn254witness.LoadSP1VKFromFile`.
type RunarGroth16VKJSON struct {
	Version         string            `json:"version"`
	Curve           string            `json:"curve"`
	NumPubInputs    int               `json:"numPubInputs"`
	Convention      string            `json:"convention"`
	Source          string            `json:"source,omitempty"`
	CircuitID       string            `json:"circuitId"`
	ProductionReady bool              `json:"productionReady"`
	CeremonyDigest  string            `json:"ceremonyDigest,omitempty"`
	AlphaG1         RunarG1JSON       `json:"alphaG1"`
	BetaNegG2       RunarG2JSON       `json:"betaNegG2"`
	GammaNegG2      RunarG2JSON       `json:"gammaNegG2"`
	DeltaNegG2      RunarG2JSON       `json:"deltaNegG2"`
	IC              []RunarG1JSON     `json:"ic"`
	PinnedPublic    map[string]string `json:"pinnedPublicInputs,omitempty"`
}

// SRSConfig configures universal KZG SRS loading, lazy fetching, and mainnet enforcement.
type SRSConfig struct {
	DataDir        string // e.g. ~/.nektar (cache stored under <DataDir>/zk/)
	Network        string // memory | regtest | testnet | main
	SRSPath        string // explicit override (or NEKTAR_ZK_SRS_PATH)
	DownloadURL    string // optional HTTPS mirror for universal Powers-of-Tau SRS (or NEKTAR_ZK_SRS_URL)
	ExpectedSHA256 string // required when downloading remote SRS (or NEKTAR_ZK_SRS_SHA256)
	AllowSynthetic bool   // permitted on memory/regtest/testnet dev; ALWAYS refused on main
	HTTPClient     *http.Client
}

// EngineConfig configures the goroutine-safe Nektar ZK prover/verifier engine.
type EngineConfig struct {
	DataDir             string
	Network             string
	Disabled            bool // true by default in CLI/server runtime until operator opts in (--enable-zk / NEKTAR_ENABLE_ZK=1)
	MaxConcurrentProves int
	SRS                 SRSConfig
	Groth16PKPath       string // optional ceremony-finalized PK for OnChainVerdictCircuit
	Groth16VKPath       string // optional ceremony-finalized VK for OnChainVerdictCircuit
	Groth16IsProduction bool   // true iff Groth16 keys came from verified >=3-contributor MPC ceremony
}

// Status summarizes live ZK engine readiness for `nektar zk status`, `nektar doctor`, and dashboard Settings.
type Status struct {
	Network           string   `json:"network"`
	Enabled           bool     `json:"enabled"`
	Experimental      bool     `json:"experimental"`
	SRSProvenance     string   `json:"srsProvenance,omitempty"`
	SRSSynthetic      bool     `json:"srsSynthetic"`
	Groth16Production bool     `json:"groth16Production"`
	CompiledCircuits  []string `json:"compiledCircuits"`
	CacheDir          string   `json:"cacheDir,omitempty"`
}
