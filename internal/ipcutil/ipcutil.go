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
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/ipc"
)

// IPCFlags holds peer-authenticated IPC listener flags (`--ipc`, `--allow-sid`, `--allow-uid`).
type IPCFlags = ipc.Flags

// BuildPeerPolicy parses comma-separated Windows SIDs / POSIX UIDs (defaulting to current Windows user SID).
func BuildPeerPolicy(allowSID, allowUID string) (ipc.PeerPolicy, error) {
	return ipc.BuildPeerPolicy(allowSID, allowUID)
}

// BindFlags registers `--ipc`, `--allow-sid`, and `--allow-uid` on fs.
func BindFlags(fs *flag.FlagSet, f *IPCFlags, envKey string) {
	ipc.BindFlags(fs, f, envKey)
}

// ListenAndServe opens a peer-authenticated OS IPC listener and returns it with a configured *http.Server.
func ListenAndServe(endpoint, allowSID, allowUID string, handler http.Handler) (net.Listener, *http.Server, error) {
	return ipc.ListenAndServe(endpoint, allowSID, allowUID, handler)
}

// ServeHTTPWithDrain starts a peer-authenticated *http.Server with drainCtx base context.
func ServeHTTPWithDrain(ctx context.Context, ln net.Listener, f IPCFlags, handler http.Handler, onClose func()) (chan error, chan struct{}, context.CancelFunc) {
	return ipc.ServeHTTPWithDrain(ctx, ln, f, handler, onClose)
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
