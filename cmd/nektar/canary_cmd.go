package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/judge"
)

func cmdCanary(args []string) error {
	fs := flag.NewFlagSet("canary", flag.ContinueOnError)
	hubsFlag := fs.String("hubs", "https://overlay.nektar.run,https://overlay2.nektar.run", "Comma-separated bare-origin Hub URLs to probe")
	probes := fs.Int("probes", 3, "Number of ls_nektar lookup probes per Hub for latency measurement")
	timeoutSec := fs.Int("timeout", 15, "Per-request HTTP timeout in seconds")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON report")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}

	var urls []string
	for part := range strings.SplitSeq(*hubsFlag, ",") {
		u := strings.TrimRight(strings.TrimSpace(part), "/")
		if u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return errors.New("canary: specify at least one Hub URL via --hubs")
	}

	rep := cli.RunCanaryReport(context.Background(), urls, max(*probes, 1), time.Duration(max(*timeoutSec, 2))*time.Second)

	if *asJSON {
		if err := printJSON(rep); err != nil {
			return err
		}
	} else {
		status := "PASS"
		if !rep.OK {
			status = "FAIL"
		}
		fmt.Printf("nektar canary [%s] %s (parity=%v)\n", status, rep.CheckedAtUTC, rep.ParityOK)
		for _, h := range rep.Hubs {
			fmt.Printf("  %-34s ready=%v manifest=%v lookup=%v topics=%d rtt=%dms p95=%dms\n",
				h.URL, h.ReadyOK, h.ManifestOK, h.LookupOK, h.TopicCount, h.LatencyMs, h.LookupP95Ms)
			for _, e := range h.Errors {
				fmt.Printf("    ! %s\n", e)
			}
		}
	}
	if !rep.OK {
		return errors.New("canary health check failed")
	}
	return nil
}

// cmdSeed commits a starter welcome Memory note onto the local node.
func cmdSeed(args []string) error {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	autoAnchor := fs.Bool("anchor", false, "Anchor seeded starter Memory on-chain immediately")
	netFlag := fs.String("network", "", "Network override")
	dataDirFlag := fs.String("data-dir", "", "Data directory override")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}

	ctx := context.Background()
	if info, ok := detectDaemon(*dataDirFlag, *netFlag); ok && info != nil {
		return fmt.Errorf("nektar daemon is already running at %s (pid %d); stop it with `nektar down` before running `nektar ops seed`", info.URL, info.PID)
	}
	rt, err := openRuntime(ctx, *netFlag, *dataDirFlag, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()

	rem, err := rt.mem.Remember(ctx, judge.RememberInput{
		Shard:      "welcome",
		Text:       "Nektar local verifiable memory initialized: remember -> anchor -> prove -> verify.",
		Source:     "nektar-seed",
		Public:     true,
		Distilled:  true,
		AutoAnchor: *autoAnchor,
	})
	if err != nil {
		return err
	}
	out := map[string]any{
		"seededMemories": []string{rem.Shard},
		"seq":            rem.Seq,
		"anchorTxid":     rem.AnchorTxID,
	}
	if *asJSON {
		return printJSON(out)
	}
	fmt.Printf("Seeded 1 starter Memory\n  memory: %s (seq=%d)\n", rem.Shard, rem.Seq)
	return nil
}
