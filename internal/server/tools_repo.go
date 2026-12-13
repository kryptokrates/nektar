package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/policy"
)

// RepoToolInput is the unified input schema for the Git-compatible `memory` tool across MCP and HTTP.
type RepoToolInput struct {
	Action         string            `json:"action"` // list|log|show|tree|read|diff|verify|commit|rm|branch|merge|tag|export|import|prove|rotate
	Memory         string            `json:"memory,omitempty"`
	Repo           string            `json:"repo,omitempty"`  // backward-compatible alias for memory
	Shard          string            `json:"shard,omitempty"` // backward-compatible alias for memory
	Branch         string            `json:"branch,omitempty"`
	Path           string            `json:"path,omitempty"`
	Text           string            `json:"text,omitempty"`
	BlobBase64     string            `json:"blobBase64,omitempty"`
	MediaType      string            `json:"mediaType,omitempty"`
	Commit         string            `json:"commit,omitempty"`
	From           string            `json:"from,omitempty"`
	To             string            `json:"to,omitempty"`
	GoodRef        string            `json:"goodRef,omitempty"`
	BadRef         string            `json:"badRef,omitempty"`
	Query          string            `json:"query,omitempty"`
	SourceBranch   string            `json:"sourceBranch,omitempty"`
	TargetBranch   string            `json:"targetBranch,omitempty"`
	NewMemory      string            `json:"newMemory,omitempty"`
	NewRepo        string            `json:"newRepo,omitempty"`
	Tag            string            `json:"tag,omitempty"`
	Message        string            `json:"message,omitempty"`
	Strategy       string            `json:"strategy,omitempty"`
	Resolutions    map[string]string `json:"resolutions,omitempty"`
	Since          string            `json:"since,omitempty"`
	ChirpURL       string            `json:"chirpUrl,omitempty"`
	CapsuleBase64  string            `json:"capsuleBase64,omitempty"`
	MergeIntoMain  *bool             `json:"mergeIntoMain,omitempty"`
	Seq            int64             `json:"seq,omitempty"`
	BatchN         int64             `json:"batchN,omitempty"`
	Seqs           []int64           `json:"seqs,omitempty"`
	Fields         []string          `json:"fields,omitempty"`
	NewOwner       string            `json:"newOwner,omitempty"`
	BorgGroup      string            `json:"borgGroup,omitempty"`
	Public         bool              `json:"public,omitempty"`
	Ontology       string            `json:"ontology,omitempty"`
	OntologyStrict bool              `json:"ontologyStrict,omitempty"`
	Level          int               `json:"level,omitempty"`
	Vault          bool              `json:"vault,omitempty"`
	AutoAnchor     bool              `json:"autoAnchor,omitempty"`
	Limit          int               `json:"limit,omitempty"`
	IncludeFlagged bool              `json:"includeFlagged,omitempty"` // share: keep notes with personal data
	WithTraces     bool              `json:"withTraces,omitempty"`     // share: also export verified ClassTrace transitions
	Format         string            `json:"format,omitempty"`         // share: "zip" (default) | "md"
	ArchiveBase64  string            `json:"archiveBase64,omitempty"`  // import: base64-encoded Open Memory Archive .zip
	DryRun         bool              `json:"dryRun,omitempty"`         // share: preview only
}

// ExecRepo executes every Git-native & SingularGrit Memory operation from one shared entry point.
func (tb *Toolbox) ExecRepo(ctx context.Context, in RepoToolInput) (any, error) {
	repo := firstNonEmpty(in.Memory, in.Repo, in.Shard)
	cc := CallerContextFor(ctx, policy.Principal{})
	var principalPtr *policy.Principal
	if cc.FromHTTP {
		p := cc.Principal
		principalPtr = &p
	}

	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "", "list", "memories":
		repos, err := tb.mem.ListReposAuthorized(ctx, cc.Principal)
		if err != nil {
			return nil, err
		}
		return map[string]any{"memories": repos, "repos": repos, "count": len(repos)}, nil
	case "log":
		commits, err := tb.mem.RepoLogAuthorized(ctx, repo, in.Branch, in.Limit, cc.Principal)
		if err != nil {
			return nil, err
		}
		return map[string]any{"memory": repo, "repo": repo, "branch": in.Branch, "commits": commits, "count": len(commits)}, nil
	case "show":
		return tb.execRepoShow(ctx, repo, in, cc)
	case "tree":
		return tb.execRepoTree(ctx, repo, in, cc)
	case "read":
		return tb.execRepoRead(ctx, repo, in, cc)
	case "diff":
		return tb.execRepoDiff(ctx, repo, in, cc)
	case "verify":
		return tb.execRepoVerify(ctx, repo, in, cc)
	case "commit":
		return tb.execRepoCommit(ctx, repo, in, cc, principalPtr)
	case "rm", "delete":
		if cc.FromHTTP && !cc.IsOperator && in.AutoAnchor {
			return nil, errors.New("operator token required for autoAnchor")
		}
		return tb.mem.DeleteFile(ctx, repo, in.Branch, in.Path, in.Message, in.AutoAnchor, principalPtr)
	case "branch", "merge":
		return tb.execRepoBranchOps(ctx, strings.ToLower(strings.TrimSpace(in.Action)), repo, in, cc, principalPtr)
	case "tag", "tags":
		return tb.execRepoTag(ctx, repo, in, cc, principalPtr)
	case "export", "import":
		return tb.execRepoCapsuleIO(ctx, strings.ToLower(strings.TrimSpace(in.Action)), repo, in, cc, principalPtr)
	case "share", "pack":
		// Space archives disclose private notes as plaintext: only the owner/operator may create one,
		// never a docked AI app acting on its own.
		if cc.FromHTTP && !cc.IsOperator {
			return nil, errors.New("operator authorization required to export a Space archive")
		}
		res, raw, err := tb.mem.ExportPack(ctx, memory.PackInput{
			Space: repo, Branch: in.Branch, Format: in.Format, Vault: in.Vault, IncludeFlagged: in.IncludeFlagged, WithTraces: in.WithTraces, DryRun: in.DryRun,
		})
		if err != nil {
			return nil, err
		}
		out := map[string]any{"pack": res}
		if len(raw) > 0 {
			enc := base64.StdEncoding.EncodeToString(raw)
			out["archiveBase64"] = enc
			out["capsuleBase64"] = enc
			if res.Format == "md" {
				out["contentType"] = "text/markdown; charset=utf-8"
			} else {
				out["contentType"] = archiveZIPContentType
			}
			out["filename"] = res.Filename
		}
		return out, nil
	case "prove":
		return tb.execRepoProve(ctx, repo, in, cc)
	case "rotate":
		if !cc.IsOperator {
			return nil, errors.New("operator token required for NektarAnchor.Rotate() owner key rotation")
		}
		if strings.TrimSpace(in.NewOwner) == "" {
			return nil, errors.New("newOwner (33-byte compressed pubkey hex or 20-byte PKH hex) is required")
		}
		return tb.mem.RotateShardOwner(ctx, repo, in.NewOwner)
	default:
		return nil, fmt.Errorf("unknown memory action %q (use list|log|show|tree|read|diff|verify|commit|rm|branch|merge|tag|export|import|prove|rotate)", in.Action)
	}
}

func (tb *Toolbox) execRepoShow(ctx context.Context, repo string, in RepoToolInput, cc CallerContext) (any, error) {
	ref := firstNonEmpty(in.Commit, in.To, in.Branch)
	c, err := tb.mem.ResolveCommitRefAuthorized(ctx, repo, ref, cc.Principal)
	if err != nil {
		return nil, err
	}
	patch, _ := tb.mem.RepoDiffPatchAuthorized(ctx, repo, "", c.CommitHash, cc.Principal, cc.DisallowBorg)
	return map[string]any{"repo": repo, "commit": c, "patch": patch}, nil
}

func (tb *Toolbox) execRepoTree(ctx context.Context, repo string, in RepoToolInput, cc CallerContext) (any, error) {
	c, tr, _, err := tb.mem.RepoTreeAuthorized(ctx, repo, in.Branch, firstNonEmpty(in.Commit, in.To), cc.Principal, cc.DisallowBorg)
	if err != nil {
		return nil, err
	}
	return map[string]any{"repo": repo, "commit": c, "tree": tr}, nil
}

func (tb *Toolbox) execRepoDiff(ctx context.Context, repo string, in RepoToolInput, cc CallerContext) (any, error) {
	changes, err := tb.mem.RepoDiffAuthorized(ctx, repo, in.From, in.To, cc.Principal, cc.DisallowBorg)
	if err != nil {
		return nil, err
	}
	patch, _ := tb.mem.RepoDiffPatchAuthorized(ctx, repo, in.From, in.To, cc.Principal, cc.DisallowBorg)
	return map[string]any{"repo": repo, "from": in.From, "to": in.To, "changes": changes, "patch": patch}, nil
}

func (tb *Toolbox) execRepoRead(ctx context.Context, repo string, in RepoToolInput, cc CallerContext) (any, error) {
	normPath, err := memrepo.NormalizePath(in.Path)
	if err != nil {
		return nil, err
	}
	c, tr, blobs, err := tb.mem.RepoTreeAuthorized(ctx, repo, in.Branch, in.Commit, cc.Principal, cc.DisallowBorg)
	if err != nil {
		return nil, err
	}
	if tr == nil {
		return nil, fmt.Errorf("file %q not found in %s", normPath, repo)
	}
	for _, e := range tr.Entries {
		if e.Path != normPath {
			continue
		}
		b, ok := blobs[e.BlobHash]
		if !ok {
			return nil, fmt.Errorf("blob %s missing for %s", e.BlobHash, normPath)
		}
		out := map[string]any{
			"repo":          repo,
			"path":          e.Path,
			"mediaType":     e.MediaType,
			"size":          e.Size,
			"contentSha256": e.ContentSHA256,
			"encrypted":     e.Encrypted,
			"chirpUrl":      e.ChirpURL,
		}
		if c != nil {
			out["commitHash"] = c.CommitHash
			out["anchorTxid"] = c.AnchorTxID
		}
		switch {
		case !b.Encrypted:
			out["text"] = string(memrepo.ResolveBlobBytes(b, tb.mem.Objects()))
		case b.BorgGroup == "" && b.LatticeEpoch > 0:
			out["latticeEpoch"] = b.LatticeEpoch
			if pt, ok := tb.mem.OpenBlobAuthorized(ctx, b, cc.Principal, cc.DisallowBorg); ok {
				out["text"] = string(pt)
			}
		default:
			out["borgGroup"] = b.BorgGroup
			out["borgEpoch"] = b.BorgEpoch
		}
		return out, nil
	}
	return nil, fmt.Errorf("file %q not found in %s", normPath, repo)
}

func (tb *Toolbox) execRepoVerify(ctx context.Context, repo string, in RepoToolInput, cc CallerContext) (any, error) {
	if strings.TrimSpace(in.CapsuleBase64) == "" && strings.TrimSpace(in.ChirpURL) == "" {
		return tb.mem.VerifyShardChainAuthorized(repo, cc.Principal) //nolint:contextcheck // VerifyShardChainAuthorized has no ctx
	}
	var raw []byte
	var err error
	if strings.TrimSpace(in.CapsuleBase64) != "" {
		raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(in.CapsuleBase64))
		if err != nil {
			return nil, fmt.Errorf("invalid capsuleBase64: %w", err)
		}
	} else {
		raw, err = bstack.ResolveChirp(tb.mem.Objects(), strings.TrimSpace(in.ChirpURL))
		if err != nil {
			return nil, err
		}
	}
	return tb.mem.InspectCapsuleAuthorized(ctx, raw, repo, cc.Principal, cc.DisallowBorg)
}

func (tb *Toolbox) execRepoCommit(ctx context.Context, repo string, in RepoToolInput, cc CallerContext, principalPtr *policy.Principal) (any, error) {
	var blob []byte
	if strings.TrimSpace(in.BlobBase64) != "" {
		dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.BlobBase64))
		if err != nil {
			return nil, fmt.Errorf("invalid blobBase64: %w", err)
		}
		blob = dec
	}
	if cc.DisallowBorg && in.BorgGroup != "" {
		return nil, errors.New("operator token required for Borg group writes")
	}
	if cc.FromHTTP && !cc.IsOperator && in.AutoAnchor {
		return nil, errors.New("operator token required for autoAnchor")
	}
	return tb.mem.Remember(ctx, memory.RememberInput{
		Shard:          repo,
		Branch:         in.Branch,
		Path:           in.Path,
		MediaType:      in.MediaType,
		Text:           in.Text,
		Blob:           blob,
		ChirpURL:       in.ChirpURL,
		CommitMessage:  in.Message,
		BorgGroup:     in.BorgGroup,
		Public:        in.Public,
		Level:         in.Level,
		Principal:     principalPtr,
		AutoAnchor:    in.AutoAnchor,
	})
}

func (tb *Toolbox) execRepoBranchOps(ctx context.Context, action, repo string, in RepoToolInput, cc CallerContext, principalPtr *policy.Principal) (any, error) {
	if !cc.IsOperator {
		return nil, fmt.Errorf("operator token required for repo %s", action)
	}
	switch action {
	case "branch":
		return tb.mem.CreateBranchAuthorized(ctx, repo, in.Branch, in.From, principalPtr)
	case "merge":
		res, err := tb.mem.MergeBranchWithOptions(ctx, memory.MergeBranchInput{
			Repo:         repo,
			SourceBranch: in.SourceBranch,
			TargetBranch: in.TargetBranch,
			Message:      in.Message,
			Strategy:     in.Strategy,
			Resolutions:  in.Resolutions,
			AutoAnchor:   in.AutoAnchor,
			Principal:    principalPtr,
		})
		if err != nil && errors.Is(err, memory.ErrMergeConflict) && res != nil {
			return map[string]any{
				"ok":             false,
				"conflict":       true,
				"error":          err.Error(),
				"baseCommitHash": res.BaseCommitHash,
				"conflicts":      res.Conflicts,
			}, nil
		}
		return res, err
	default:
		return nil, fmt.Errorf("unknown repo branch op %q", action)
	}
}

func (tb *Toolbox) execRepoTag(ctx context.Context, repo string, in RepoToolInput, cc CallerContext, principalPtr *policy.Principal) (any, error) {
	if strings.TrimSpace(in.Tag) == "" {
		tags, err := tb.mem.ListTagsAuthorized(repo, cc.Principal) //nolint:contextcheck // ListTagsAuthorized has no ctx
		if err != nil {
			return nil, err
		}
		return map[string]any{"repo": repo, "tags": tags}, nil
	}
	if !cc.IsOperator {
		return nil, errors.New("operator token required for repo tag")
	}
	return tb.mem.CreateTagAuthorized(ctx, repo, in.Tag, in.Commit, in.Message, principalPtr)
}

func (tb *Toolbox) execRepoCapsuleIO(ctx context.Context, action, repo string, in RepoToolInput, cc CallerContext, principalPtr *policy.Principal) (any, error) {
	if !cc.IsOperator {
		return nil, fmt.Errorf("operator token required for repo %s", action)
	}
	if action == "export" {
		if in.Vault {
			res, _, _, err := tb.mem.ExportVaultCapsule(ctx, repo, in.Branch, in.Since)
			return res, err
		}
		shareP := memory.ShareableCapsulePrincipal()
		if cc.Principal.Level < shareP.Level {
			shareP = cc.Principal
		}
		res, _, _, err := tb.mem.ExportCapsuleAuthorized(ctx, repo, in.Branch, in.Since, shareP, cc.DisallowBorg)
		return res, err
	}
	var raw []byte
	if strings.TrimSpace(in.CapsuleBase64) != "" {
		dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.CapsuleBase64))
		if err != nil {
			return nil, fmt.Errorf("invalid capsuleBase64: %w", err)
		}
		raw = dec
	}
	merge := true
	if in.MergeIntoMain != nil {
		merge = *in.MergeIntoMain
	}
	return tb.mem.ImportCapsuleWithOpts(ctx, raw, in.ChirpURL, repo, in.TargetBranch, merge, &memory.CapsuleImportOpts{
		Principal:     principalPtr,
		MergeStrategy: in.Strategy,
		Resolutions:   in.Resolutions,
	})
}

func (tb *Toolbox) execRepoProve(ctx context.Context, repo string, in RepoToolInput, cc CallerContext) (any, error) {
	if len(in.Seqs) > 0 {
		return tb.mem.ProveSubsetAuthorized(ctx, repo, in.BatchN, in.Seqs, cc.Principal)
	}
	seq := in.Seq
	if seq <= 0 && strings.TrimSpace(in.Commit) != "" {
		c, err := tb.mem.ResolveCommitRefAuthorized(ctx, repo, in.Commit, cc.Principal)
		if err != nil {
			return nil, err
		}
		seq = c.Seq
	}
	if seq <= 0 {
		return nil, errors.New("repo prove requires seq (or commit) with fields[], or batchN + seqs[]")
	}
	fields := in.Fields
	if len(fields) == 0 {
		fields = []string{"source", "modelId", "time", "path"}
	}
	return tb.mem.ProveFragmentFieldsAuthorized(ctx, repo, seq, fields, cc.Principal)
}

// marshalPrettyJSON formats an MCP resource payload cleanly.
func marshalPrettyJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}
