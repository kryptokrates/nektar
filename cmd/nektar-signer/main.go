// Command nektar-signer is the isolated §7 custody daemon (arXiv:2506.13246) holding wallet
// master keys, Locked Vault decryption, KeyRing minting, and BSV signing outside nektar-memory.
// Default build is pure-Go CGO_ENABLED=0; optional -tags libsecp256k1 links exclusively here.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/lightwebinc/bcommon/wirewallet"

	"github.com/kryptokrates/nektar-core/ipc"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/signer"
	"github.com/kryptokrates/nektar-core/wallet"
)

type walletBackend struct {
	eng *wallet.Engine
}

func (b *walletBackend) IdentityPubHex() string {
	return b.eng.IdentityPubHex()
}

func (b *walletBackend) SigningPubKeyHex(context.Context) (string, error) {
	return b.eng.IdentityPubHex(), nil
}

func (b *walletBackend) SignDigest(_ context.Context, _ []byte) (string, string, error) {
	return "", b.IdentityPubHex(), fmt.Errorf("nektar-signer: digest signing requires explicit domain-bound wallet action wiring")
}

func (b *walletBackend) MintKeyRing(_ context.Context, _ lattice.KeyRingRequest) (*lattice.KeyRing, error) {
	return nil, fmt.Errorf("nektar-signer: lattice state attachment pending full hardened provisioning")
}

func (b *walletBackend) UnlockLockedVaultItem(_ context.Context, _ string, _ int64) ([]byte, error) {
	return nil, fmt.Errorf("nektar-signer: Locked Vault unlock requires interactive/cold-key hardware provisioning")
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	network := flag.String("network", "main", "network profile (main | testnet)")
	dataDir := flag.String("data-dir", "", "custody data directory owned exclusively by signer OS principal")
	endpoint := flag.String("endpoint", "", "peer-authenticated IPC endpoint (default: OS-native nektar-<net>-signer)")
	allowSID := flag.String("allow-sid", "", "comma-separated authorized client Windows SIDs")
	flag.Parse()

	dir := strings.TrimSpace(*dataDir)
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".nektar-signer", *network)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("nektar-signer: mkdir %s: %w", dir, err)
	}
	seal, err := signer.NewOSKeySealProvider(dir)
	if err != nil {
		return fmt.Errorf("nektar-signer: init key seal provider: %w", err)
	}
	eng, err := wallet.Open(wallet.Config{
		Dir:     filepath.Join(dir, "wallet"),
		Mainnet: *network == "main",
	})
	if err != nil {
		return fmt.Errorf("nektar-signer: open wallet custody: %w", err)
	}
	defer func() { _ = eng.Close() }()

	ep := strings.TrimSpace(*endpoint)
	if ep == "" {
		ep = ipc.DefaultEndpoint(*network, ipc.RoleSigner)
	}
	var pol ipc.PeerPolicy
	if runtime.GOOS == "windows" {
		if raw := strings.TrimSpace(*allowSID); raw != "" {
			for s := range strings.SplitSeq(raw, ",") {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					pol.AllowedSIDs = append(pol.AllowedSIDs, trimmed)
				}
			}
		} else if sid, sErr := ipc.CurrentUserSID(); sErr == nil && sid != "" {
			pol.AllowedSIDs = []string{sid}
		}
	}

	broker, err := signer.NewBroker(signer.Config{
		Backend:        &walletBackend{eng: eng},
		Seal:           seal,
		OperatorPubHex: strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_PUBKEY")),
		WalletHandler:  wirewallet.Serve(eng),
	})
	if err != nil {
		return fmt.Errorf("nektar-signer: init broker: %w", err)
	}
	ln, err := ipc.Listen(ep, pol)
	if err != nil {
		return fmt.Errorf("nektar-signer: listen %s: %w", ep, err)
	}
	srv := ipc.NewHTTPServer(pol, broker.Handler())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
		_ = ln.Close()
	}()
	safeEp := strings.NewReplacer("\r", "", "\n", "").Replace(ep)
	log.Printf("nektar-signer listening on %q (backend=%s seal=%s operatorPinned=%v)", // #nosec G706 -- CR/LF stripped via safeEp + %q
		safeEp, signer.CryptoBackend(), seal.Kind(), strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_PUBKEY")) != "")
	if err := srv.Serve(ln); err != nil {
		log.Printf("nektar-signer stopped: %v", err)
	}
	return nil
}
