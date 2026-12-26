package main

import (
	"context"
	"net/http"

	"github.com/kryptokrates/nektar/internal/cli"
)

func cmdDomainDocs(args []string) error {
	return cli.RunDomainDocs(args, envOr("NEKTAR_HANDLE", "alice"), envOr("NEKTAR_NETWORK", "main"), envOr("NEKTAR_BBOX_OFFICE", "default"), resolveDomainDocsPubKey, nil)
}

func resolveDomainDocsPubKey(netName, dataDir string, hubURL *string) string {
	if info, ok := detectDaemon(dataDir, netName); ok && info != nil {
		if raw, err := callLiveAPI(info, http.MethodGet, "/.well-known/nektar", nil); err == nil {
			if m, okM := raw.(map[string]any); okM {
				if *hubURL == "" {
					if hosts, okH := m["hosts"].([]any); okH && len(hosts) > 0 {
						*hubURL, _ = hosts[0].(string)
					}
				}
				if pub, _ := m["identityPub"].(string); pub != "" {
					return pub
				}
			}
		}
	}
	rt, err := openRuntime(context.Background(), netName, dataDir, DefaultLocalPort)
	if err != nil || rt == nil {
		return ""
	}
	defer rt.closeFn()
	if rt.disc != nil {
		if *hubURL == "" {
			if hosts := rt.disc.ActiveHosts(); len(hosts) > 0 {
				*hubURL = hosts[0]
			}
		}
		return rt.disc.AnnouncePubHex()
	}
	if rt.mem != nil && rt.mem.Chain() != nil {
		return rt.mem.Chain().IdentityPubHex()
	}
	return ""
}
