package cli

import (
	"encoding/json"
	"fmt"
	"strings"
)

// StoreCreatorSummary holds the quarantined Creator & Oracle expansion telemetry (`nektar store status`),
// answering C1 (IP boundary), C2 (UNPROVABLE buyer demand gaps), and C3 (Oracle & Community Pool settlement).
type StoreCreatorSummary struct {
	Running             bool     `json:"running"`
	Network             string   `json:"network"`
	VerdictPriceSats    uint64   `json:"verdictPriceSats"`
	FiatCheckoutEnabled bool     `json:"fiatCheckoutEnabled"`
	AcceptZeroConf      bool     `json:"acceptZeroConf"`
	PoolMinPayers       int      `json:"communityPoolMinPayers"`
	PoolMinEndorseSats  uint64   `json:"communityPoolMinEndorseSats"`
	PoolMinSats         uint64   `json:"communityPoolMinSats"`
	PoolTotal           int      `json:"poolTotal"`
	PoolPromoted        int      `json:"poolPromoted"`
	PoolQuarantined     int      `json:"poolQuarantined"`
	SettledQueries      uint64   `json:"settledQueries"`
	SettledSats         uint64   `json:"settledSats"`
	PaymentExceptions   uint64   `json:"paymentExceptions"`
	OfferCount          uint64   `json:"offerCount"`
	TunnelOfferCount    uint64   `json:"tunnelOfferCount"`
	ActiveTunnelHubs    []string `json:"activeTunnelHubs,omitempty"`
	UnprovableCount     int      `json:"unprovableCount"`
	UnprovableSamples   []string `json:"unprovableSamples,omitempty"`
	BalanceSats         string   `json:"balanceSats,omitempty"`
	WalletAddress       string   `json:"walletAddress,omitempty"`
	SpendGuard          string   `json:"spendGuard,omitempty"`
}

// BuildStoreCreatorSummary normalizes live HTTP or offline runtime maps/slices into a StoreCreatorSummary.
func BuildStoreCreatorSummary(running bool, cfgRaw, statusRaw, poolRaw any, unprovableAtoms []string) StoreCreatorSummary {
	sum := StoreCreatorSummary{
		Running:       running,
		PoolMinPayers: 3,
	}
	if cfgMap := toStringMap(cfgRaw); cfgMap != nil {
		if inner := toStringMap(cfgMap["config"]); inner != nil {
			if st := toStringMap(cfgMap["settlement"]); st != nil {
				sum.SettledQueries = toUint64(st["settledQueries"])
				sum.SettledSats = toUint64(st["settledSats"])
				sum.PaymentExceptions = toUint64(st["exceptionsCount"])
			}
			if tun := toStringMap(cfgMap["tunnel"]); tun != nil {
				sum.OfferCount = toUint64(tun["offerCount"])
				sum.TunnelOfferCount = toUint64(tun["tunnelOfferCount"])
				if rawHubs, ok := tun["activeHubs"].([]any); ok {
					for _, h := range rawHubs {
						if s := cleanMapString(h); s != "" {
							sum.ActiveTunnelHubs = append(sum.ActiveTunnelHubs, s)
						}
					}
				}
			}
			cfgMap = inner
		}
		sum.VerdictPriceSats = toUint64(cfgMap["verdictPriceSats"])
		sum.FiatCheckoutEnabled, _ = cfgMap["fiatCheckoutEnabled"].(bool)
		sum.AcceptZeroConf, _ = cfgMap["acceptZeroConf"].(bool)
		if p := int(toUint64(cfgMap["communityPoolMinPayers"])); p > 0 {
			sum.PoolMinPayers = p
		}
		sum.PoolMinEndorseSats = toUint64(cfgMap["communityPoolMinEndorseSats"])
		sum.PoolMinSats = toUint64(cfgMap["communityPoolMinSats"])
	}
	if stMap := toStringMap(statusRaw); stMap != nil {
		sum.Network = cleanMapString(stMap["network"])
		sum.BalanceSats = cleanMapString(stMap["balanceSats"])
		sum.WalletAddress = cleanMapString(stMap["fundAddress"])
		if sg := toStringMap(stMap["spendGuard"]); sg != nil {
			sum.SpendGuard = fmt.Sprintf("%v/%v sats today (maxFee=%v)", sg["spentToday"], sg["maxPerDay"], sg["maxFee"])
		}
	}
	for _, sub := range extractPoolSubmissions(poolRaw) {
		sum.PoolTotal++
		status := strings.ToLower(cleanMapString(sub["status"]))
		if status == "promoted" || status == "proven" {
			sum.PoolPromoted++
		} else {
			sum.PoolQuarantined++
		}
	}
	sum.UnprovableCount = len(unprovableAtoms)
	seen := make(map[string]bool)
	for _, atom := range unprovableAtoms {
		clean := strings.TrimSpace(atom)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		sum.UnprovableSamples = append(sum.UnprovableSamples, clean)
		if len(sum.UnprovableSamples) >= 3 {
			break
		}
	}
	return sum
}

// FormatStoreCreatorStatus renders the plain-English Creator & Live Oracle report (`C1–C3`)
// strictly inside `nektar store` (kept 100% out of the daily `nektar` cockpit).
func FormatStoreCreatorStatus(v StoreCreatorSummary) string {
	var b strings.Builder
	state := "offline snapshot"
	if v.Running {
		state = "live daemon"
	}
	if strings.TrimSpace(v.Network) != "" {
		state += " · " + strings.TrimSpace(v.Network)
	}
	fmt.Fprintf(&b, "● nektar store — Creator & Live Oracle Expansion (%s)\n\n", state)

	// C1: Can other AIs pay per check without me giving away my private Memory or rulebook?
	b.WriteString("  IP & Privacy Boundary (C1)\n")
	b.WriteString("    Private Memory : Working Memory & Locked Vault stay 100% on this machine\n")
	b.WriteString("    Oracle Output : Selective-disclosure nektarr1.* proof capped at Public (zero .zip dumps)\n\n")

	// C2: Which missing facts or rules are buyers asking my Oracle for (`UNPROVABLE` demand)?
	b.WriteString("  Unmet Buyer Demand — UNPROVABLE Gaps (C2)\n")
	if v.UnprovableCount == 0 {
		b.WriteString("    Recorded Gaps : 0 UNPROVABLE oracle checks recorded yet\n\n")
	} else {
		fmt.Fprintf(&b, "    Recorded Gaps : %d UNPROVABLE check(s) (missing facts/rules buyers asked for)\n", v.UnprovableCount)
		for _, sample := range v.UnprovableSamples {
			fmt.Fprintf(&b, "      • %s\n", sample)
		}
		b.WriteString("\n")
	}

	// C3: How many paid queries settled, how many sats did my Oracle earn, and are my wallet & tunnel healthy?
	b.WriteString("  Oracle Pricing, Earnings, Pool & Tunnel (C3)\n")
	if v.VerdictPriceSats > 0 {
		fmt.Fprintf(&b, "    Oracle Price  : %d sats / answer (HTTP 402 BRC-105 pay-per-verdict active)\n", v.VerdictPriceSats)
	} else {
		b.WriteString("    Oracle Price  : per-offer pricing (0 global floor; publish offers via `nektar hub`)\n")
	}
	fmt.Fprintf(&b, "    Earned Total  : %d settled paid quer(y/ies) · %d sats gross", v.SettledQueries, v.SettledSats)
	if v.PaymentExceptions > 0 {
		fmt.Fprintf(&b, " · %d exception(s) awaiting review", v.PaymentExceptions)
	}
	b.WriteString("\n")
	switch {
	case v.TunnelOfferCount > 0 && len(v.ActiveTunnelHubs) > 0:
		fmt.Fprintf(&b, "    Tunnel Health : CONNECTED (%d hub stream(s) · %d/%d offer(s) tunneled)\n",
			len(v.ActiveTunnelHubs), v.TunnelOfferCount, v.OfferCount)
	case v.TunnelOfferCount > 0:
		fmt.Fprintf(&b, "    Tunnel Health : OFFLINE / RECONNECTING (0 active streams · %d/%d offer(s) tunneled)\n",
			v.TunnelOfferCount, v.OfferCount)
	case v.OfferCount > 0:
		fmt.Fprintf(&b, "    Tunnel Health : direct HTTPS (%d published offer(s), 0 tunneled)\n", v.OfferCount)
	default:
		b.WriteString("    Tunnel Health : idle (no published Live Oracle offers)\n")
	}
	fmt.Fprintf(&b, "    Community Pool: %d submission(s) (%d promoted · %d quarantined · >=%d payers & %d sats floor)\n",
		v.PoolTotal, v.PoolPromoted, v.PoolQuarantined, max(v.PoolMinPayers, 3), v.PoolMinSats)
	if v.BalanceSats != "" || v.WalletAddress != "" {
		bal := v.BalanceSats
		if bal == "" {
			bal = "0"
		}
		if v.WalletAddress != "" {
			fmt.Fprintf(&b, "    Settlement    : %s sats (%s)\n", bal, v.WalletAddress)
		} else {
			fmt.Fprintf(&b, "    Settlement    : %s sats\n", bal)
		}
	}
	if v.SpendGuard != "" {
		fmt.Fprintf(&b, "    SpendGuard    : %s\n", v.SpendGuard)
	}
	b.WriteString("\n  Subcommands: nektar store <status|config|list|submit|endorse|evaluate> [--json]\n")
	return b.String()
}

func toStringMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func extractPoolSubmissions(poolRaw any) []map[string]any {
	if poolRaw == nil {
		return nil
	}
	raw, err := json.Marshal(poolRaw)
	if err != nil {
		return nil
	}
	var wrapped struct {
		Submissions []map[string]any `json:"submissions"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Submissions != nil {
		return wrapped.Submissions
	}
	var direct []map[string]any
	if json.Unmarshal(raw, &direct) == nil {
		return direct
	}
	return nil
}

func toUint64(v any) uint64 {
	switch n := v.(type) {
	case uint64:
		return n
	case int64:
		if n > 0 {
			return uint64(n)
		}
	case int:
		if n > 0 {
			return uint64(n)
		}
	case float64:
		if n > 0 {
			return uint64(n)
		}
	}
	return 0
}

func cleanMapString(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprintf("%v", v))
	if s == "<nil>" {
		return ""
	}
	return s
}

// ExtractShardList extracts shard names from `/v1/lawbooks` JSON responses.
func ExtractShardList(lbOut any) []string {
	m := toStringMap(lbOut)
	raw, _ := m["shards"].([]any)
	var out []string
	for _, s := range raw {
		if name := cleanMapString(s); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// ExtractUnprovableAtoms extracts `shard: queryAtom` entries from `/v1/ledger/{shard}/transitions` responses.
func ExtractUnprovableAtoms(shard string, trOut any) []string {
	m := toStringMap(trOut)
	trs, _ := m["transitions"].([]any)
	var out []string
	for _, item := range trs {
		row := toStringMap(item)
		if strings.EqualFold(cleanMapString(row["verdict"]), "UNPROVABLE") {
			out = append(out, shard+": "+cleanMapString(row["queryAtom"]))
		}
	}
	return out
}
