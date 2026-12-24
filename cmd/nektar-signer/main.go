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
	"github.com/kryptokrates/nektar-core/signer"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	network := flag.String("network", "main", "network profile (main | testnet | memory)")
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	backend, err := openCustodyBackend(ctx, *network, dir)
	if err != nil {
		return fmt.Errorf("nektar-signer: open custody backend: %w", err)
	}
	defer func() { _ = backend.Close() }()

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
		Backend:        backend,
		Seal:           seal,
		OperatorPubHex: strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_PUBKEY")),
		WalletHandler:  wirewallet.Serve(backend.port.WalletInterface()),
	})
	if err != nil {
		return fmt.Errorf("nektar-signer: init broker: %w", err)
	}
	ln, err := ipc.Listen(ep, pol)
	if err != nil {
		return fmt.Errorf("nektar-signer: listen %s: %w", ep, err)
	}
	srv := ipc.NewHTTPServer(pol, broker.Handler())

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
