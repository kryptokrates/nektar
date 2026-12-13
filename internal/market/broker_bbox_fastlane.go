package market

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/lightwebinc/bbox/boxrec"
	"github.com/lightwebinc/bbox/reader"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
)

const fastlaneTxPrefix = "fl-"

// tryDeliverBboxFastlane attempts 0-conf cold-start delivery of a sealed E2E boxrec.Envelope to
// any target Nektar Hub advertising `fastlane: true` in `GET /.well-known/nektar/relay` while the
// agent's initial `bb\x02` carrier funding tree is still awaiting its first block confirmation.
func (b *Broker) tryDeliverBboxFastlane(ctx context.Context, d sealedBboxDelivery) error {
	if b == nil || b.disc == nil || b.mem == nil || b.mem.Chain() == nil || len(d.EnvelopeCBOR) == 0 {
		return errors.New("market: fast-lane unavailable")
	}
	hosts := d.Hosts
	if len(hosts) == 0 {
		hosts = b.disc.ActiveHosts()
	}
	if len(hosts) == 0 {
		return errors.New("market: no hosts for bbox fast-lane")
	}
	envCommit := sha256.Sum256(d.EnvelopeCBOR)
	envB64 := base64.StdEncoding.EncodeToString(d.EnvelopeCBOR)
	var lastErr error
	for _, rawHost := range hosts {
		h := strings.TrimRight(strings.TrimSpace(rawHost), "/")
		if h == "" {
			continue
		}
		desc, dErr := b.disc.FetchHubRelayDescriptor(ctx, h)
		if dErr != nil || !desc.Fastlane {
			continue
		}
		if err := b.postBboxFastlaneToHost(ctx, h, desc, d.Office, envCommit, envB64, d.RelaySecretHex); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("market: no target hub supports bbox fast-lane")
}

func (b *Broker) postBboxFastlaneToHost(
	ctx context.Context,
	hostURL string,
	desc discovery.HubRelayDescriptor,
	office string,
	envCommit [32]byte,
	envB64 string,
	relaySecretHex string,
) error {
	headers := map[string]string{
		"Content-Type": "application/json",
	}
	var relayHdr string
	if desc.MinRelayFeeSats > 0 {
		var rErr error
		relayHdr, rErr = b.fundRelayBountyHeaderForCommit(ctx, []string{hostURL}, envCommit, relaySecretHex)
		if rErr != nil {
			return rErr
		}
		if relayHdr == "" {
			return errors.New("market: paid fast-lane requires relay secret to fund NektarRelayBounty")
		}
	}
	endpoint := hostURL + "/v1/bbox/fastlane"
	sendOnce := func(powSol string) (int, string, []byte, error) {
		payload := map[string]any{
			"office":     office,
			"envCborB64": envB64,
		}
		if relayHdr != "" {
			payload["relayBounty"] = relayHdr
		}
		if powSol != "" {
			payload["pow"] = powSol
		}
		body, _ := json.Marshal(payload)
		resp, _, err := discovery.FetchWithBRC104And105Detailed(
			ctx, b.mem.Chain(), b.httpClient, nil, nil, "bbox_fastlane",
			http.MethodPost, endpoint, headers, body,
		)
		if err != nil || resp == nil {
			return 0, "", nil, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		_ = resp.Body.Close()
		return resp.StatusCode, strings.TrimSpace(resp.Header.Get("X-Nektar-PoW-Challenge")), raw, nil
	}

	statusCode, powHdr, raw, err := sendOnce("")
	if err != nil {
		return err
	}
	if statusCode == http.StatusTooManyRequests {
		statusCode, raw, err = retryFastlaneWithPoW(powHdr, raw, sendOnce)
		if err != nil {
			return err
		}
	}
	if statusCode != http.StatusCreated && statusCode != http.StatusOK {
		return fmt.Errorf("market: bbox fast-lane %s HTTP %d: %s", hostURL, statusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func retryFastlaneWithPoW(powHdr string, raw []byte, sendOnce func(string) (int, string, []byte, error)) (int, []byte, error) {
	chal := extractFastlanePoWChallenge(powHdr, raw)
	if chal == "" {
		return http.StatusTooManyRequests, raw, nil
	}
	sol, err := core.SolvePoW(chal)
	if err != nil {
		return 0, nil, fmt.Errorf("market: solve fast-lane PoW: %w", err)
	}
	code, _, outRaw, sErr := sendOnce(sol)
	return code, outRaw, sErr
}

func extractFastlanePoWChallenge(powHdr string, raw []byte) string {
	if powHdr != "" {
		return powHdr
	}
	var cObj struct {
		PoWChallenge string `json:"powChallenge"`
	}
	if json.Unmarshal(raw, &cObj) == nil {
		return strings.TrimSpace(cObj.PoWChallenge)
	}
	return ""
}

func (b *Broker) drainBboxFastlaneHosts(ctx context.Context, hosts []string, syncDirect bool) bool {
	if b == nil || b.disc == nil || b.mem == nil || b.mem.Chain() == nil || len(hosts) == 0 {
		return false
	}
	gotAny := false
	for _, rawHost := range hosts {
		h := strings.TrimRight(strings.TrimSpace(rawHost), "/")
		if h == "" {
			continue
		}
		desc, dErr := b.disc.FetchHubRelayDescriptor(ctx, h)
		if dErr != nil || !desc.Fastlane {
			continue
		}
		qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		resp, _, err := discovery.FetchWithBRC104And105Detailed(
			qCtx, b.mem.Chain(), b.httpClient, nil, nil, "bbox_fastlane_inbox",
			http.MethodGet, h+"/v1/bbox/fastlane/inbox", nil, nil,
		)
		cancel()
		if err != nil || resp == nil {
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		var parsed struct {
			OK    bool `json:"ok"`
			Items []struct {
				Office       string `json:"office"`
				EnvCommitHex string `json:"envCommitHex"`
				EnvCBORB64   string `json:"envCborB64"`
				Created      uint64 `json:"created"`
			} `json:"items"`
		}
		if json.Unmarshal(raw, &parsed) != nil || !parsed.OK || len(parsed.Items) == 0 {
			continue
		}
		for _, item := range parsed.Items {
			txID := fastlaneTxPrefix + strings.ToLower(strings.TrimSpace(item.EnvCommitHex))
			if b.hasSeenBboxTx(txID) {
				continue
			}
			envCBOR, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(item.EnvCBORB64))
			if decErr != nil || len(envCBOR) == 0 {
				continue
			}
			sum := sha256.Sum256(envCBOR)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(item.EnvCommitHex)) {
				continue
			}
			env, envErr := boxrec.DecodeEnvelope(envCBOR)
			if envErr != nil || env == nil {
				continue
			}
			gotAny = true
			b.bboxWakes.Add(1)
			rItem := &reader.Item{
				Txid: txID,
				Admission: &boxrec.Admission{
					Kind: boxrec.TxEnvelope,
					Carrier: &boxrec.Carrier{
						Envelope:   env,
						Record:     envCBOR,
						Commitment: sum,
						Owner:      env.From,
					},
				},
			}
			if syncDirect {
				if hErr := b.handleBboxItem(ctx, h, rItem); hErr != nil {
					log.Printf("market: sync fast-lane handleBboxItem id=%s: %v", txID, hErr)
				}
			} else {
				_ = b.enqueueBboxItem(ctx, h, rItem, false)
			}
		}
	}
	return gotAny
}

func (b *Broker) ackBboxFastlaneAsync(hubURL, envCommitHex, relaySecretHex string) {
	if b == nil || b.mem == nil || b.mem.Chain() == nil || strings.TrimSpace(hubURL) == "" || len(envCommitHex) != 64 {
		return
	}
	h := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	body, _ := json.Marshal(map[string]any{
		"envCommitHex":      strings.ToLower(strings.TrimSpace(envCommitHex)),
		"deliverySecretHex": strings.TrimSpace(relaySecretHex),
	})
	b.spawnTracked(10*time.Second, func(rCtx context.Context) {
		resp, _, err := discovery.FetchWithBRC104And105Detailed(
			rCtx, b.mem.Chain(), b.httpClient, nil, nil, "bbox_fastlane_ack",
			http.MethodPost, h+"/v1/bbox/fastlane/ack",
			map[string]string{"Content-Type": "application/json"}, body,
		)
		if err == nil && resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
	})
}
