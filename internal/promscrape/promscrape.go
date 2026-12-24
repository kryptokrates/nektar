package promscrape

import (
	"slices"
	"strconv"
	"strings"
)

// LocalSnapshot summarizes Prometheus metrics scraped from the local daemon endpoint.
type LocalSnapshot struct {
	Network             string             `json:"network"`
	UptimeSeconds       float64            `json:"uptimeSeconds"`
	Goroutines          float64            `json:"goroutines"`
	HeapAllocBytes      float64            `json:"heapAllocBytes"`
	WalletConfirmedSats float64            `json:"walletConfirmedSats"`
	WalletPendingSats   float64            `json:"walletPendingSats"`
	WalletUTXOCount     float64            `json:"walletUtxoCount"`
	SPVTipHeight        float64            `json:"spvTipHeight"`
	SPVTipAgeSeconds    float64            `json:"spvTipAgeSeconds"`
	SPVValidTotal       float64            `json:"spvValidTotal"`
	SPVInvalidTotal     float64            `json:"spvInvalidTotal"`
	ActiveSubscriptions float64            `json:"activeSubscriptions"`
	GASPSyncLagSeconds  float64            `json:"gaspSyncLagSeconds"`
	SweepErrorsTotal    float64            `json:"sweepErrorsTotal"`
	DiskFreeBytes       float64            `json:"diskFreeBytes"`
	DiskFreeRatio       float64            `json:"diskFreeRatio"`
	PostageDepth        map[string]float64 `json:"postageDepth,omitempty"`
	FragmentsTotal      float64            `json:"fragmentsTotal"`
	ReceiptsTotal       float64            `json:"receiptsTotal"`
	DealsTotal          float64            `json:"dealsTotal"`
	RawText             string             `json:"rawText"`
}

// HubSnapshot summarizes readiness and optional Prometheus metrics scraped from a Hub peer.
type HubSnapshot struct {
	URL              string  `json:"url"`
	Reachable        bool    `json:"reachable"`
	Status           string  `json:"status"`
	Version          string  `json:"version,omitempty"`
	Network          string  `json:"network,omitempty"`
	LatencyMs        int64   `json:"latencyMs"`
	GASPPeers        int     `json:"gaspPeers"`
	GASPLagSeconds   int64   `json:"gaspLagSeconds"`
	GASPSyncErrors   int64   `json:"gaspSyncErrors"`
	SSESubscribers   int     `json:"sseSubscribers"`
	Topics           int     `json:"topics"`
	Lookups          int     `json:"lookups"`
	TokenConfigured  bool    `json:"tokenConfigured"`
	MetricsStatus    string  `json:"metricsStatus"` // "live", "forbidden", "no_token", "error"
	MetricsError     string  `json:"metricsError,omitempty"`
	UptimeSeconds    float64 `json:"uptimeSeconds,omitempty"`
	Goroutines       float64 `json:"goroutines,omitempty"`
	HeapAllocBytes   float64 `json:"heapAllocBytes,omitempty"`
	DiskFreeBytes    float64 `json:"diskFreeBytes,omitempty"`
	DiskFreeRatio    float64 `json:"diskFreeRatio,omitempty"`
	SPVTipHeight     float64 `json:"spvTipHeight,omitempty"`
	SPVTipAgeSeconds float64 `json:"spvTipAgeSeconds,omitempty"`
	Records          float64 `json:"records,omitempty"`
	JournalLines     float64 `json:"journalLines,omitempty"`
	RawText          string  `json:"rawText,omitempty"`
}

// Sample is a single parsed Prometheus text exposition metric line.
type Sample struct {
	Name   string
	Labels string
	Value  float64
}

// ApplyHubSamples parses Prometheus exposition text and populates live fields on snap.
func ApplyHubSamples(text string, snap *HubSnapshot) {
	samples := ParseSamples(text)
	snap.MetricsStatus = "live"
	snap.UptimeSeconds = FirstMetric(samples, "nektar_uptime_seconds")
	snap.Goroutines = FirstMetric(samples, "go_goroutines")
	snap.HeapAllocBytes = FirstMetric(samples, "go_memstats_heap_alloc_bytes")
	snap.DiskFreeBytes = FirstMetric(samples, "nektar_disk_free_bytes")
	snap.DiskFreeRatio = FirstMetric(samples, "nektar_disk_free_ratio")
	snap.SPVTipHeight = FirstMetric(samples, "nektar_spv_tip_height")
	snap.SPVTipAgeSeconds = FirstMetric(samples, "nektar_spv_tip_age_seconds")
	snap.Records = FirstMetric(samples, "nektar_records")
	snap.JournalLines = FirstMetric(samples, "nektar_journal_lines")
	snap.RawText = text
}

// ParseSamples parses Prometheus text format lines into numeric samples, ignoring comments and invalid lines.
func ParseSamples(text string) []Sample {
	lines := strings.Split(text, "\n")
	out := make([]Sample, 0, len(lines)/3)
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, labels, valStr, ok := splitPromLine(line)
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(valStr, 64)
		if err != nil {
			continue
		}
		out = append(out, Sample{Name: name, Labels: labels, Value: v})
	}
	return out
}

func splitPromLine(line string) (name, labels, valStr string, ok bool) {
	if idx := strings.IndexByte(line, '{'); idx > 0 {
		end := strings.IndexByte(line[idx:], '}')
		if end <= 0 {
			return "", "", "", false
		}
		name = line[:idx]
		labels = line[idx+1 : idx+end]
		rest := strings.Fields(line[idx+end+1:])
		if len(rest) == 0 {
			return "", "", "", false
		}
		return name, labels, rest[0], true
	}
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return "", "", "", false
	}
	return parts[0], "", parts[1], true
}

// FirstMetric returns the value of the first sample matching name, or 0 if absent.
func FirstMetric(samples []Sample, name string) float64 {
	for _, s := range samples {
		if s.Name == name {
			return s.Value
		}
	}
	return 0
}

// ExtractLabel returns the quoted value of key inside a raw Prometheus label set.
func ExtractLabel(labels, key string) string {
	needle := key + `="`
	_, after, ok := strings.Cut(labels, needle)
	if !ok {
		return ""
	}
	before0, _, ok0 := strings.Cut(after, "\"")
	if !ok0 {
		return ""
	}
	return before0
}

// ParseLocalSnapshot parses Prometheus exposition text from the local daemon into a LocalSnapshot.
func ParseLocalSnapshot(text, network string) LocalSnapshot {
	samples := ParseSamples(text)
	snap := LocalSnapshot{
		Network:             network,
		UptimeSeconds:       FirstMetric(samples, "nektar_uptime_seconds"),
		Goroutines:          FirstMetric(samples, "go_goroutines"),
		HeapAllocBytes:      FirstMetric(samples, "go_memstats_heap_alloc_bytes"),
		WalletConfirmedSats: FirstMetric(samples, "nektar_wallet_confirmed_sats"),
		WalletPendingSats:   FirstMetric(samples, "nektar_wallet_pending_sats"),
		WalletUTXOCount:     FirstMetric(samples, "nektar_wallet_utxo_count"),
		SPVTipHeight:        FirstMetric(samples, "nektar_spv_tip_height"),
		SPVTipAgeSeconds:    FirstMetric(samples, "nektar_spv_tip_age_seconds"),
		ActiveSubscriptions: FirstMetric(samples, "nektar_hub_active_subscriptions"),
		GASPSyncLagSeconds:  FirstMetric(samples, "nektar_gasp_sync_lag_seconds"),
		SweepErrorsTotal:    FirstMetric(samples, "nektar_sweep_errors_total"),
		DiskFreeBytes:       FirstMetric(samples, "nektar_disk_free_bytes"),
		DiskFreeRatio:       FirstMetric(samples, "nektar_disk_free_ratio"),
		FragmentsTotal:      FirstMetric(samples, "nektar_fragments_total"),
		ReceiptsTotal:       FirstMetric(samples, "nektar_receipts_total"),
		DealsTotal:          FirstMetric(samples, "nektar_deals_total"),
		PostageDepth:        make(map[string]float64),
		RawText:             text,
	}
	for _, s := range samples {
		switch s.Name {
		case "nektar_spv_verifications_total":
			res := ExtractLabel(s.Labels, "result")
			if res == "valid" {
				snap.SPVValidTotal += s.Value
			} else if slices.Contains([]string{"invalid", "timeout"}, res) {
				snap.SPVInvalidTotal += s.Value
			}
		case "nektar_postage_tree_depth":
			if tree := ExtractLabel(s.Labels, "tree"); tree != "" {
				snap.PostageDepth[tree] = s.Value
			}
		}
	}
	return snap
}
