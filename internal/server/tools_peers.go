package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar/internal/policy"
)

// PeersToolInput drives the `peers` discovery & LightBSV Hub join tool across MCP, REST, and CLI.
type PeersToolInput struct {
	Refresh  bool   `json:"refresh,omitempty"`
	JoinHub  string `json:"joinHub,omitempty"`
	LeaveHub string `json:"leaveHub,omitempty"`
}

func (tb *Toolbox) ExecPeers(ctx context.Context, refresh bool) map[string]any {
	res, _ := tb.ExecPeersWithInput(ctx, PeersToolInput{Refresh: refresh})
	return res
}

func (tb *Toolbox) ExecPeersWithInput(ctx context.Context, in PeersToolInput) (map[string]any, error) {
	cc := CallerContextFor(ctx, policy.Principal{})
	var joinedURL string
	var joinedDiscovered []string
	if strings.TrimSpace(in.JoinHub) != "" {
		if cc.FromHTTP && !cc.IsOperator {
			return nil, fmt.Errorf("operator token required to join a Hub over HTTP")
		}
		if tb.disc == nil {
			return nil, fmt.Errorf("discovery service unavailable")
		}
		u, disc, err := tb.disc.JoinHost(ctx, strings.TrimSpace(in.JoinHub))
		if err != nil {
			return nil, err
		}
		joinedURL = u
		joinedDiscovered = disc
		in.Refresh = true
	}
	if strings.TrimSpace(in.LeaveHub) != "" {
		if cc.FromHTTP && !cc.IsOperator {
			return nil, fmt.Errorf("operator token required to leave a Hub over HTTP")
		}
		if tb.disc == nil {
			return nil, fmt.Errorf("discovery service unavailable")
		}
		if err := tb.disc.LeaveHost(strings.TrimSpace(in.LeaveHub)); err != nil { //nolint:contextcheck // LeaveHost has no ctx
			return nil, err
		}
		in.Refresh = true
	}

	var peers []discovery.PeerInfo
	var hosts []string
	var hubs []discovery.HubCatalogEntry
	if tb.disc != nil {
		hosts = tb.disc.ActiveHosts() //nolint:contextcheck // ActiveHosts has no ctx
		if in.Refresh {
			peers, _ = tb.disc.DiscoverPeers(ctx, hosts)
		} else {
			peers = tb.disc.Peers()
			if len(peers) == 0 && len(hosts) > 0 {
				peers, _ = tb.disc.DiscoverPeers(ctx, hosts)
			}
		}
		hubs = tb.disc.ProbeHubCatalog(ctx, in.Refresh)
	}
	out := map[string]any{
		"hosts":    hosts,
		"hubs":     hubs,
		"peers":    peers,
		"bounties": []any{},
	}
	if joinedURL != "" {
		out["joinedHub"] = joinedURL
		out["discoveredHubs"] = joinedDiscovered
	}
	return out, nil
}
