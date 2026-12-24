package cli

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	proofArchiveTagRe = regexp.MustCompile(`(?s)<script\s+id="nektar-archive"[^>]*>(.*?)</script>`)
	proofMetaTagRe    = regexp.MustCompile(`(?s)<script\s+id="nektar-meta"[^>]*>(.*?)</script>`)
	proofWorkMDTagRe  = regexp.MustCompile(`(?s)<pre\s+id="work-md"[^>]*>(.*?)</pre>`)
)

// BuildIsolatedChildEnv returns an env slice overriding HOME/XDG/APPDATA paths when homeOverride is provided.
func BuildIsolatedChildEnv(base []string, homeOverride, bridgeExe string) []string {
	overrides := make(map[string]string)
	if bridgeExe != "" {
		overrides["NEKTAR_MCP_BRIDGE_EXE"] = bridgeExe
	}
	if homeOverride != "" {
		overrides["HOME"] = homeOverride
		overrides["USERPROFILE"] = homeOverride
		overrides["APPDATA"] = filepath.Join(homeOverride, "AppData", "Roaming")
		overrides["LOCALAPPDATA"] = filepath.Join(homeOverride, "AppData", "Local")
		overrides["XDG_CONFIG_HOME"] = filepath.Join(homeOverride, ".config")
		overrides["HERMES_HOME"] = filepath.Join(homeOverride, ".hermes")
	}
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		matched := false
		for okKey := range overrides {
			if strings.EqualFold(k, okKey) {
				matched = true
				break
			}
		}
		if !matched {
			out = append(out, kv)
		}
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

// IsProofCardHTMLOnDisk reports whether filePath is a standalone `.proof.html` Proof Card.
func IsProofCardHTMLOnDisk(p string) bool {
	if p == "" || !strings.HasSuffix(strings.ToLower(strings.TrimSpace(p)), ".html") {
		return false
	}
	raw, err := os.ReadFile(filepath.Clean(p)) //nolint:gosec // explicit operator CLI verification path
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), `id="nektar-archive"`)
}

// ExtractVerifiedProofCardZip verifies the visible Markdown SHA-256 and embedded base64 archive SHA-256
// of a `.proof.html` document (from raw bytes) and returns the inner `.zip` payload.
func ExtractVerifiedProofCardZip(label string, rawHTML []byte) ([]byte, error) {
	text := string(rawHTML)
	metaMatch := proofMetaTagRe.FindStringSubmatch(text)
	archMatch := proofArchiveTagRe.FindStringSubmatch(text)
	mdMatch := proofWorkMDTagRe.FindStringSubmatch(text)
	if len(metaMatch) < 2 || len(archMatch) < 2 || len(mdMatch) < 2 {
		return nil, fmt.Errorf("%s is missing embedded Proof Card verification blocks", label)
	}
	var meta struct {
		MDSha256      string `json:"mdSha256"`
		ArchiveSha256 string `json:"archiveSha256"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(metaMatch[1])), &meta); err != nil {
		return nil, fmt.Errorf("malformed Proof Card metadata JSON: %w", err)
	}
	unescapedMD := html.UnescapeString(mdMatch[1])
	mdSum := sha256.Sum256([]byte(unescapedMD))
	if gotMD := hex.EncodeToString(mdSum[:]); meta.MDSha256 != "" && !strings.EqualFold(gotMD, meta.MDSha256) {
		return nil, fmt.Errorf("TAMPER DETECTED in Proof Card HTML body: visible text SHA-256 %s != signed %s", gotMD, meta.MDSha256)
	}
	cleanB64 := strings.Join(strings.Fields(archMatch[1]), "")
	zipBytes, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil || len(zipBytes) == 0 {
		return nil, fmt.Errorf("decode embedded Proof Card .zip archive: %w", err)
	}
	zipSum := sha256.Sum256(zipBytes)
	if gotZip := hex.EncodeToString(zipSum[:]); meta.ArchiveSha256 != "" && !strings.EqualFold(gotZip, meta.ArchiveSha256) {
		return nil, fmt.Errorf("TAMPER DETECTED in Proof Card archive payload: SHA-256 %s != signed %s", gotZip, meta.ArchiveSha256)
	}
	return zipBytes, nil
}
