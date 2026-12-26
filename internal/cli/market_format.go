package cli

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FormatMarketOverview renders a clean, plain-English summary of the native 1bsv Memory Fragment Marketplace
// (`nektar market`), showing active fragment listings, Hub replica agreement, Wanted bounties, and money flow.
func FormatMarketOverview(running bool, network string, overviewRaw any) string {
	m := toMarketMap(overviewRaw)
	metrics := toMarketMap(m["metrics"])
	state := "offline snapshot"
	if running {
		state = "live daemon"
	}
	if strings.TrimSpace(network) != "" {
		state += " · " + strings.TrimSpace(network)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "● nektar market — Memory Fragment Marketplace (%s)\n\n", state)

	earned, spent, fees := toMarketUint64(metrics["earnedSats"]), toMarketUint64(metrics["spentSats"]), toMarketUint64(metrics["feesSats"])
	activeListings, activeHubs := toMarketUint64(metrics["activeListings"]), toMarketUint64(metrics["activeHubs"])
	openBounties, matchedBounties := toMarketUint64(metrics["openBounties"]), toMarketUint64(metrics["matchedBounties"])
	allAgree, _ := metrics["allHubsAgree"].(bool)

	agreeLabel := "all connected Hubs agree"
	if activeHubs == 0 {
		agreeLabel = "local store ready (0 remote Hubs connected)"
	} else if !allAgree {
		agreeLabel = "replica drift detected across Hubs"
	}

	b.WriteString("  Flow & Privacy\n")
	fmt.Fprintf(&b, "    Ledger        : +%d sats earned · -%d sats spent · %d sats miner/relay fees\n", earned, spent, fees)
	fmt.Fprintf(&b, "    Presence      : %d active listing(s) · %d Hub(s) (%s)\n", activeListings, activeHubs, agreeLabel)
	b.WriteString("    Trust Boundary: Context & Vault ([!LOCK] / bsecret://) never leave this machine\n\n")

	pubSlice, _ := m["published"].([]any)
	b.WriteString("  Published by You\n")
	if len(pubSlice) == 0 {
		b.WriteString("    (none yet — preview with `nektar market publish <space#seq> --dry-run`)\n\n")
	} else {
		for _, item := range pubSlice {
			writeMarketListingLine(&b, toMarketMap(item))
		}
		b.WriteString("\n")
	}

	bountySlice, _ := m["bounties"].([]any)
	b.WriteString("  Wanted Bounties\n")
	if len(bountySlice) == 0 && openBounties == 0 {
		b.WriteString("    (0 open bounties — post demand with `nektar market bounty post \"<topic>\" --sats 500`)\n\n")
	} else {
		if matchedBounties > 0 {
			fmt.Fprintf(&b, "    ★ %d bounty/bounties match non-Vault fragments already in your local Memory!\n", matchedBounties)
		}
		for _, item := range bountySlice {
			row := toMarketMap(item)
			matches, _ := row["matchedLocal"].([]any)
			matchNote := ""
			if len(matches) > 0 {
				matchNote = fmt.Sprintf(" · MATCH: %s", cleanMarketStr(toMarketMap(matches[0])["ref"]))
			}
			fmt.Fprintf(&b, "    • [%s] %q · %d sats (%s)%s\n",
				shortMarketID(cleanMarketStr(row["wantId"])), cleanMarketStr(row["query"]),
				toMarketUint64(row["rewardSats"]), cleanMarketStr(row["status"]), matchNote)
		}
		b.WriteString("\n")
	}

	histSlice, _ := m["history"].([]any)
	b.WriteString("  Where the Money Went\n")
	if len(histSlice) == 0 {
		b.WriteString("    (no commercial events recorded yet)\n")
	} else {
		for i := range min(len(histSlice), 5) {
			writeMarketLedgerLine(&b, toMarketMap(histSlice[i]))
		}
	}
	b.WriteString("\n  Commands: nektar market <overview|publish|retract|discover|buy|bounty|reclaim|history> [--json]\n")
	return b.String()
}

// FormatMarketPublishResult formats either a `--dry-run` Shared-vs-Private preview or a live Hub publication receipt.
func FormatMarketPublishResult(raw any, dryRun bool) string {
	m := toMarketMap(raw)
	if inner := toMarketMap(m["listing"]); inner != nil {
		m = inner
	}
	var b strings.Builder
	title := cleanMarketStr(m["title"])
	if title == "" {
		title = cleanMarketStr(m["space"])
	}
	price := toMarketUint64(m["priceSats"])
	priceLabel := "FREE (0 sats)"
	if price > 0 {
		priceLabel = fmt.Sprintf("%d sats", price)
	}
	if dryRun {
		fmt.Fprintf(&b, "● nektar market publish (DRY-RUN PREVIEW) — %s · %s\n\n", title, priceLabel)
	} else {
		fmt.Fprintf(&b, "● Published [%s] — %s · %s\n\n", cleanMarketStr(m["offerId"]), title, priceLabel)
	}
	if refs := extractMarketRefs(m); len(refs) > 0 {
		fmt.Fprintf(&b, "  Fragments   : %s\n", strings.Join(refs, ", "))
	}
	if cleanMarketStr(m["productKind"]) == "keyring_pass" {
		fmt.Fprintf(&b, "  Epoch Pass  : epochs [%d..%d] (revocable via RotateEpoch)\n", toMarketUint64(m["minEpoch"]), toMarketUint64(m["maxEpoch"]))
	}
	if hubs := joinMarketStrings(m["confirmedHubs"]); hubs != "" {
		fmt.Fprintf(&b, "  Confirmed   : %s\n", hubs)
	} else if hubs := joinMarketStrings(m["targetHubs"]); hubs != "" {
		fmt.Fprintf(&b, "  Target Hubs : %s\n", hubs)
	}
	shared, _ := m["shared"].([]any)
	kept, _ := m["keptPrivate"].([]any)
	fmt.Fprintf(&b, "\n  Shared (%d)\n", len(shared))
	for _, s := range shared {
		fmt.Fprintf(&b, "    + %s\n", cleanMarketStr(toMarketMap(s)["label"]))
	}
	fmt.Fprintf(&b, "  Kept Private on This Machine (%d)\n", len(kept))
	if len(kept) == 0 {
		b.WriteString("    • All Vault ([!LOCK] / bsecret://) & unshared Context notes stay local\n")
	} else {
		for _, k := range kept {
			fmt.Fprintf(&b, "    🔒 %s\n", cleanMarketStr(toMarketMap(k)["label"]))
		}
	}
	return b.String()
}

// FormatMarketHistory renders the plain-English "Where the money went" commercial ledger.
func FormatMarketHistory(raw any) string {
	m := toMarketMap(raw)
	rows, _ := m["history"].([]any)
	var b strings.Builder
	fmt.Fprintf(&b, "● nektar market history — Where the Money Went (%d event(s))\n\n", len(rows))
	if len(rows) == 0 {
		b.WriteString("  (no commercial events recorded yet)\n")
		return b.String()
	}
	for _, item := range rows {
		writeMarketLedgerLine(&b, toMarketMap(item))
	}
	return b.String()
}

func extractMarketRefs(row map[string]any) []string {
	var refs []string
	if frags, ok := row["fragments"].([]any); ok {
		for _, f := range frags {
			if r := cleanMarketStr(toMarketMap(f)["ref"]); r != "" {
				refs = append(refs, r)
			}
		}
	}
	return refs
}

func writeMarketListingLine(b *strings.Builder, row map[string]any) {
	price := toMarketUint64(row["priceSats"])
	priceStr := "0 sats (free)"
	if price > 0 {
		priceStr = fmt.Sprintf("%d sats", price)
	}
	refPart := strings.Join(extractMarketRefs(row), ", ")
	if refPart == "" && cleanMarketStr(row["productKind"]) == "keyring_pass" {
		refPart = fmt.Sprintf("%s epochs[%d..%d]", cleanMarketStr(row["space"]), toMarketUint64(row["minEpoch"]), toMarketUint64(row["maxEpoch"]))
	}
	hubs := joinMarketStrings(row["confirmedHubs"])
	if hubs == "" {
		hubs = "local"
	}
	fmt.Fprintf(b, "    • [%s] %s (%s) · %s · Hubs: %s · %d sold (+%d sats) [%s]\n",
		shortMarketID(cleanMarketStr(row["offerId"])), cleanMarketStr(row["title"]), refPart, priceStr, hubs,
		toMarketUint64(row["soldCount"]), toMarketUint64(row["earnedSats"]), cleanMarketStr(row["status"]))
}

func writeMarketLedgerLine(b *strings.Builder, row map[string]any) {
	arrow := "•"
	switch cleanMarketStr(row["direction"]) {
	case "in":
		arrow = "↙ IN "
	case "out":
		arrow = "↗ OUT"
	case "self":
		arrow = "↺ SYS"
	}
	who := cleanMarketStr(row["counterpartyHandle"])
	if who == "" {
		who = shortMarketID(cleanMarketStr(row["counterpartyPubHex"]))
	}
	if who != "" {
		who = " · " + who
	}
	hub := cleanMarketStr(row["hubUrl"])
	if hub != "" {
		hub = " via " + hub
	}
	fmt.Fprintf(b, "    %s  %s%s%s · gross %d sats (fee %d) -> net %d sats [%s]\n",
		arrow, cleanMarketStr(row["headline"]), who, hub,
		toMarketUint64(row["grossSats"]), toMarketUint64(row["feeSats"]), toMarketUint64(row["netSats"]), cleanMarketStr(row["status"]))
}

func toMarketMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func toMarketUint64(v any) uint64 {
	switch n := v.(type) {
	case uint64:
		return n
	case int64:
		return uint64(max(n, 0))
	case int:
		return uint64(max(n, 0))
	case float64:
		if n > 0 {
			return uint64(n)
		}
	}
	return 0
}

func cleanMarketStr(v any) string {
	if v == nil {
		return ""
	}
	if s := strings.TrimSpace(fmt.Sprintf("%v", v)); s != "<nil>" {
		return s
	}
	return ""
}

func joinMarketStrings(v any) string {
	if s, ok := v.([]string); ok {
		return strings.Join(s, ", ")
	}
	var out []string
	if arr, ok := v.([]any); ok {
		for _, item := range arr {
			if c := cleanMarketStr(item); c != "" {
				out = append(out, c)
			}
		}
	}
	return strings.Join(out, ", ")
}

func shortMarketID(id string) string {
	if len(id) <= 14 {
		return id
	}
	return id[:14]
}
