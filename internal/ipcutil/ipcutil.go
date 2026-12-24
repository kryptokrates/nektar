// Package ipcutil centralizes peer-authenticated IPC listener construction and signer probing
// shared across cmd/nektar and internal/server (arXiv:2506.13246 §7).
package ipcutil

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/ipc"
)

// BuildPeerPolicy parses comma-separated Windows SIDs / POSIX UIDs (defaulting to current Windows user SID).
func BuildPeerPolicy(allowSID, allowUID string) (ipc.PeerPolicy, error) {
	var pol ipc.PeerPolicy
	if raw := strings.TrimSpace(allowUID); raw != "" {
		for s := range strings.SplitSeq(raw, ",") {
			if t := strings.TrimSpace(s); t != "" {
				uid, err := strconv.Atoi(t)
				if err != nil {
					return pol, fmt.Errorf("invalid allow-uid %q: %w", t, err)
				}
				pol.AllowedUIDs = append(pol.AllowedUIDs, uid)
			}
		}
	}
	if runtime.GOOS == "windows" {
		if raw := strings.TrimSpace(allowSID); raw != "" {
			for s := range strings.SplitSeq(raw, ",") {
				if t := strings.TrimSpace(s); t != "" {
					pol.AllowedSIDs = append(pol.AllowedSIDs, t)
				}
			}
		} else if sid, err := ipc.CurrentUserSID(); err == nil && sid != "" {
			pol.AllowedSIDs = []string{sid}
		}
	}
	return pol, nil
}

// IPCFlags holds peer-authenticated IPC listener flags (`--ipc`, `--allow-sid`, `--allow-uid`).
type IPCFlags struct{ Endpoint, AllowSID, AllowUID string }

// BindFlags registers `--ipc`, `--allow-sid`, and `--allow-uid` on fs.
func BindFlags(fs *flag.FlagSet, f *IPCFlags, envKey string) {
	fs.StringVar(&f.Endpoint, "ipc", strings.TrimSpace(strings.Trim(envKey, " ")), "Peer-authenticated IPC endpoint (Named Pipe or Unix socket)")
	fs.StringVar(&f.AllowSID, "allow-sid", "", "Comma-separated authorized client Windows SIDs for --ipc")
	fs.StringVar(&f.AllowUID, "allow-uid", "", "Comma-separated authorized client POSIX UIDs for --ipc")
}

// ListenAndServe opens a peer-authenticated OS IPC listener and returns it with a configured *http.Server.
func ListenAndServe(endpoint, allowSID, allowUID string, handler http.Handler) (net.Listener, *http.Server, error) {
	pol, err := BuildPeerPolicy(allowSID, allowUID)
	if err != nil {
		return nil, nil, err
	}
	ln, err := ipc.Listen(endpoint, pol)
	if err != nil {
		return nil, nil, fmt.Errorf("listen ipc %s: %w", endpoint, err)
	}
	return ln, ipc.NewHTTPServer(pol, handler), nil
}

// ServeHTTPWithDrain starts a peer-authenticated *http.Server with drainCtx base context.
func ServeHTTPWithDrain(ctx context.Context, ln net.Listener, f IPCFlags, handler http.Handler, onClose func()) (chan error, chan struct{}, context.CancelFunc) {
	drainCtx, cancelDrain := context.WithCancel(context.WithoutCancel(ctx))
	pol, _ := BuildPeerPolicy(f.AllowSID, f.AllowUID)
	httpSrv := ipc.NewHTTPServer(pol, handler)
	httpSrv.BaseContext = func(net.Listener) context.Context { return drainCtx }
	serveErrCh := make(chan error, 1)
	go func() { serveErrCh <- httpSrv.Serve(ln) }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		cancelDrain()
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		_ = ln.Close()
		if onClose != nil {
			onClose()
		}
	}()
	return serveErrCh, done, cancelDrain
}

// SignerInfo captures the JSON fields reported by GET /signer/v1/info.
type SignerInfo struct {
	OK                bool   `json:"ok"`
	CryptoBackend     string `json:"cryptoBackend"`
	SealKind          string `json:"sealKind"`
	OperatorPubPinned bool   `json:"operatorPubPinned"`
	LockedVaultGated  bool   `json:"lockedVaultGated"`
	PeerVerified      bool   `json:"peerVerified"`
}

// ProbeSigner actively dials endpoint over peer-authenticated OS IPC and validates GET /signer/v1/info.
func ProbeSigner(ctx context.Context, endpoint string) (*SignerInfo, error) {
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		return nil, fmt.Errorf("empty signer endpoint")
	}
	cli := ipc.DialHTTPClient(ep, 2*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://nektar-signer/signer/v1/info", nil)
	if err != nil {
		return nil, err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("signer info probe returned HTTP %d", resp.StatusCode)
	}
	var info SignerInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || !info.OK {
		return nil, fmt.Errorf("invalid signer info payload")
	}
	return &info, nil
}
