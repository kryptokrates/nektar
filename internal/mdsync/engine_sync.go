package mdsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/gofrs/flock"
	"github.com/natefinch/atomic"

	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

func (e *Engine) fileMutex(absPath string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	m, ok := e.fileLocks[absPath]
	if !ok {
		m = &sync.Mutex{}
		e.fileLocks[absPath] = m
	}
	return m
}

func (e *Engine) recordEchoHash(normBytes []byte) {
	sum := sha256.Sum256(normBytes)
	hx := hex.EncodeToString(sum[:])
	e.mu.Lock()
	e.echoHashes[hx] = time.Now().UnixNano()
	if len(e.echoHashes) > 256 {
		for k := range e.echoHashes {
			delete(e.echoHashes, k)
			if len(e.echoHashes) <= 128 {
				break
			}
		}
	}
	e.mu.Unlock()
}

func (e *Engine) consumeEchoHash(normBytes []byte) bool {
	sum := sha256.Sum256(normBytes)
	hx := hex.EncodeToString(sum[:])
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.echoHashes[hx]; ok {
		delete(e.echoHashes, hx)
		return true
	}
	return false
}

func (e *Engine) relPathFor(absPath string) string {
	rel, err := filepath.Rel(e.rootDir, absPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return filepath.Base(absPath)
	}
	return filepath.ToSlash(rel)
}

func (e *Engine) stateKVKey(relPath string) string {
	return "mdsync_file_v1:" + e.repo + ":" + relPath
}

func (e *Engine) loadFileState(relPath string) fileSyncState {
	var st fileSyncState
	if e.mem != nil && e.mem.DB() != nil {
		_, _ = e.mem.DB().GetJSON(e.stateKVKey(relPath), &st)
	}
	if st.Sections == nil {
		st.Sections = make(map[string]sectionSyncState)
	}
	st.RelPath = relPath
	return st
}

func (e *Engine) saveFileState(st fileSyncState) error {
	if e.mem == nil || e.mem.DB() == nil {
		return nil
	}
	return e.mem.DB().SetJSON(e.stateKVKey(st.RelPath), st)
}

func (e *Engine) resolveVaultJournalPaths() []string {
	var paths []string
	if e.dataDir != "" {
		paths = append(paths, filepath.Join(e.dataDir, "vault-journal.nktvault"))
	} else {
		paths = append(paths, filepath.Join(e.rootDir, ".nektar-local", "vault-journal.nktvault"))
	}
	if e.mem != nil && e.mem.DB() != nil {
		if bCfg, ok := backup.LoadPersistedConfig(e.mem.DB()); ok && strings.TrimSpace(bCfg.Dir) != "" {
			paths = append(paths, filepath.Join(strings.TrimSpace(bCfg.Dir), "vault-journal.nktvault"))
		}
	}
	return paths
}

// SyncFile synchronizes a single `.md` planning file under cross-process advisory locking:
// (1) 3-way merges any concurrent MCP updates, (2) batch-commits only modified CommonMark sections,
// and (3) siphons `[!ONLY-ME]` blocks into CLKA Level 80 behind the 4-step pre-scrub durability barrier.
func (e *Engine) SyncFile(ctx context.Context, targetPath string) (*SyncReport, error) {
	absPath, err := filepath.Abs(strings.TrimSpace(targetPath))
	if err != nil {
		return nil, err
	}
	fMu := e.fileMutex(absPath)
	fMu.Lock()
	defer fMu.Unlock()

	lockPath := absPath + ".nektar.lock"
	fl := flock.New(lockPath)
	locked, lErr := fl.TryLockContext(ctx, 25*time.Millisecond)
	if lErr != nil || !locked {
		return nil, fmt.Errorf("mdsync: acquire cross-process lock for %s: %w", absPath, lErr)
	}
	defer func() {
		_ = fl.Unlock()
		_ = os.Remove(lockPath)
	}()

	rawBytes, rErr := os.ReadFile(absPath) //nolint:gosec // operator-watched workspace markdown file
	if rErr != nil {
		return nil, rErr
	}
	normBytes := bytes.ReplaceAll(rawBytes, []byte("\r\n"), []byte("\n"))
	rep := &SyncReport{Repo: e.repo, Branch: e.branch, ScannedFiles: 1}
	if e.consumeEchoHash(normBytes) {
		return rep, nil
	}

	relPath := e.relPathFor(absPath)
	state := e.loadFileState(relPath)
	plan := ParseMarkdownPlan(relPath, normBytes)

	mergedBytes, mergedRemote, conflicts := e.reconcileRemoteMemoryEdits(normBytes, plan, &state)
	if mergedRemote {
		rep.MergedRemoteEdits++
		normBytes = mergedBytes
		plan = ParseMarkdownPlan(relPath, normBytes)
	}

	secSeqBySlug, err := e.commitChangedSections(ctx, plan, conflicts, &state, rep)
	if err != nil {
		return rep, err
	}

	diskNeedsWrite := mergedRemote
	outBytes := normBytes
	if len(plan.OnlyMeBlocks) > 0 {
		scrubbed, sErr := e.siphonOnlyMeBlocks(ctx, siphonBatchReq{
			origDiskBytes: origDiskBytes(rawBytes),
			workingBytes:  outBytes,
			absPath:       absPath,
			plan:          plan,
			secSeqBySlug:  secSeqBySlug,
		}, rep)
		if sErr != nil {
			return rep, sErr
		}
		outBytes = scrubbed
		diskNeedsWrite = true
		rep.ScrubbedFiles = append(rep.ScrubbedFiles, relPath)
	}

	if diskNeedsWrite {
		if err := e.atomicSwapChecked(absPath, rawBytes, outBytes); err != nil {
			return rep, err
		}
	}

	diskSum := sha256.Sum256(outBytes)
	state.DiskSHA = hex.EncodeToString(diskSum[:])
	if err := e.saveFileState(state); err != nil {
		return rep, err
	}
	return rep, nil
}

func (e *Engine) commitChangedSections(
	ctx context.Context,
	plan ParsedPlan,
	conflicts map[string]sectionConflict,
	state *fileSyncState,
	rep *SyncReport,
) (map[string]int64, error) {
	secSeqBySlug := make(map[string]int64, len(plan.Sections))
	var inputs []memory.RememberInput
	var changedSections []ParsedSection

	for _, sec := range plan.Sections {
		prev, hasPrev := state.Sections[sec.Slug]
		if hasPrev && prev.SHA256Hex == sec.SHA256Hex && prev.Seq > 0 {
			rep.SkippedSections++
			secSeqBySlug[sec.Slug] = prev.Seq
			continue
		}
		var refines []core.RefinementEdge
		if hasPrev && prev.Seq > 0 {
			refines = append(refines, core.RefinementEdge{
				Kind:        core.RefinementSupersedes,
				TargetShard: e.repo,
				TargetSeq:   prev.Seq,
				Reason:      "markdown-section-update",
			})
		}
		if cf, hasConflict := conflicts[sec.Slug]; hasConflict && cf.remoteSeq > 0 {
			refines = append(refines, core.RefinementEdge{
				Kind:        core.RefinementContradicts,
				TargetShard: e.repo,
				TargetSeq:   cf.remoteSeq,
				Reason:      "concurrent-agent-edit-conflict",
			})
			rep.ConflictEdgesLinked++
		}
		inputs = append(inputs, memory.RememberInput{
			Shard:         e.repo,
			Branch:        e.branch,
			Path:          sec.Path,
			MediaType:     "text/markdown",
			Text:          sec.PublicText,
			Source:        "mdsync",
			Level:         e.sectionLevel,
			Class:         "plan-section",
			Refines:       refines,
			CommitMessage: fmt.Sprintf("mdsync: %s", sec.Path),
		})
		changedSections = append(changedSections, sec)
	}

	if len(inputs) == 0 {
		return secSeqBySlug, nil
	}
	results, err := e.mem.RememberBatch(ctx, inputs)
	if err != nil {
		return nil, err
	}
	for i, res := range results {
		if res == nil {
			continue
		}
		sec := changedSections[i]
		secSeqBySlug[sec.Slug] = res.Seq
		state.Sections[sec.Slug] = sectionSyncState{
			Seq:        res.Seq,
			SHA256Hex:  sec.SHA256Hex,
			PublicText: sec.PublicText,
		}
		rep.UpdatedSections++
		rep.CreatedSeqs = append(rep.CreatedSeqs, res.Seq)
	}
	return secSeqBySlug, nil
}

type siphonBatchReq struct {
	origDiskBytes []byte
	workingBytes  []byte
	absPath       string
	plan          ParsedPlan
	secSeqBySlug  map[string]int64
}

func origDiskBytes(b []byte) []byte { return b }

func (e *Engine) siphonOnlyMeBlocks(
	ctx context.Context,
	req siphonBatchReq,
	rep *SyncReport,
) ([]byte, error) {
	// Verify disk file was not modified before committing vault fragments.
	curDisk, err := os.ReadFile(req.absPath) //nolint:gosec // operator-watched workspace markdown file
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(curDisk, req.origDiskBytes) {
		return nil, errors.New("mdsync: markdown file changed concurrently during sync; retrying on next settle")
	}

	inputs := make([]memory.RememberInput, 0, len(req.plan.OnlyMeBlocks))
	for i, blk := range req.plan.OnlyMeBlocks {
		var refines []core.RefinementEdge
		if parentSeq := req.secSeqBySlug[blk.SectionSlug]; parentSeq > 0 {
			refines = append(refines, core.RefinementEdge{
				Kind:        core.RefinementRefines,
				TargetShard: e.repo,
				TargetSeq:   parentSeq,
				Reason:      "only-me-vault-constraint",
			})
		}
		vaultPath := fmt.Sprintf("%s.__only_me_%d", blk.SectionPath, i)
		inputs = append(inputs, memory.RememberInput{
			Shard:         e.repo,
			Branch:        e.branch,
			Path:          vaultPath,
			MediaType:     "text/markdown",
			Text:          blk.Plaintext,
			Source:        "mdsync-only-me",
			Level:         OnlyMeVaultLevel,
			Class:         "only-me-vault",
			Refines:       refines,
			CommitMessage: fmt.Sprintf("mdsync: seal Only Me vault constraint (%s)", blk.SectionPath),
		})
	}

	results, err := e.mem.RememberBatch(ctx, inputs)
	if err != nil {
		return nil, err
	}

	journalPaths := e.resolveVaultJournalPaths()
	walletIface := e.mem.Chain().WalletInterface()
	reps := make([]StubReplacement, 0, len(req.plan.OnlyMeBlocks))

	for i, blk := range req.plan.OnlyMeBlocks {
		res := results[i]
		if res == nil || res.Seq <= 0 {
			return nil, errors.New("mdsync: pre-scrub barrier failed (missing committed Only Me seq)")
		}
		// Barrier Step 1 & 2: Confirm durable SQLite record + CLKA Level-80 round-trip decryption match!
		stored, gErr := e.mem.DB().GetFragment(e.repo, res.Seq)
		if gErr != nil {
			return nil, fmt.Errorf("mdsync: pre-scrub barrier failed loading %s#%d: %w", e.repo, res.Seq, gErr)
		}
		if stored.Level < OnlyMeVaultLevel || len(stored.Ciphertext) == 0 {
			return nil, fmt.Errorf("mdsync: pre-scrub barrier failed (%s#%d not CLKA-encrypted at Level 80)", e.repo, res.Seq)
		}
		opened, ok := e.mem.OpenLocalFragmentPreview(ctx, stored)
		if !ok || strings.TrimSpace(opened) != strings.TrimSpace(blk.Plaintext) {
			return nil, fmt.Errorf("mdsync: pre-scrub barrier failed round-trip decrypt check on %s#%d", e.repo, res.Seq)
		}
		ehHex := core.ToHex(core.ComputeEH(stored.Ciphertext))

		// Barrier Step 3: Append & fsync encrypted vault-journal.nktvault BEFORE scrubbing disk!
		jEntry := VaultJournalEntry{
			Memory:       e.repo,
			Seq:          res.Seq,
			SectionPath:  blk.SectionPath,
			RelPath:      req.plan.RelPath,
			CiphertextEH: ehHex,
			Plaintext:    blk.Plaintext,
			CreatedAt:    time.Now().Unix(),
		}
		if e.journalHook != nil {
			if hErr := e.journalHook(ctx, jEntry); hErr != nil {
				return nil, fmt.Errorf("mdsync: pre-scrub journal hook failed: %w", hErr)
			}
		}
		if jErr := AppendVaultJournal(ctx, walletIface, journalPaths, jEntry); jErr != nil {
			return nil, jErr
		}

		reps = append(reps, StubReplacement{
			StartByte:   blk.StartByte,
			EndByte:     blk.EndByte,
			Replacement: FormatLockedStub(e.repo, res.Seq, ehHex),
		})
		rep.SiphonedOnlyMe++
		rep.OnlyMeSeqs = append(rep.OnlyMeSeqs, res.Seq)
	}

	return ApplyStubReplacements(req.workingBytes, reps), nil
}

func (e *Engine) atomicSwapChecked(absPath string, expectedOrig, nextBytes []byte) error {
	curDisk, err := os.ReadFile(absPath) //nolint:gosec // operator-watched workspace markdown file
	if err != nil {
		return err
	}
	if !bytes.Equal(curDisk, expectedOrig) {
		return errors.New("mdsync: aborting atomic rewrite because file was modified concurrently on disk")
	}
	e.recordEchoHash(nextBytes)
	return atomic.WriteFile(absPath, bytes.NewReader(nextBytes))
}

// UnsealFile decrypts every `[!LOCKED]` stub in targetPath back into `> [!ONLY-ME]` Markdown blocks
// on disk. Strictly requires operator authorization (principal.Level >= 100); agent principals fail closed.
func UnsealFile(ctx context.Context, mem *memory.Service, targetPath string, principal policy.Principal) (int, error) {
	if mem == nil {
		return 0, errors.New("mdsync: memory service is required")
	}
	if principal.Level < 100 {
		return 0, ErrOperatorRequiredForUnseal
	}
	absPath, err := filepath.Abs(strings.TrimSpace(targetPath))
	if err != nil {
		return 0, err
	}
	lockPath := absPath + ".nektar.lock"
	fl := flock.New(lockPath)
	locked, lErr := fl.TryLockContext(ctx, 25*time.Millisecond)
	if lErr != nil || !locked {
		return 0, fmt.Errorf("mdsync: lock %s for unseal: %w", absPath, lErr)
	}
	defer func() {
		_ = fl.Unlock()
		_ = os.Remove(lockPath)
	}()

	rawBytes, err := os.ReadFile(absPath) //nolint:gosec // explicit operator unseal path
	if err != nil {
		return 0, err
	}
	plan := ParseMarkdownPlan(filepath.Base(absPath), rawBytes)
	if len(plan.LockedStubs) == 0 {
		return 0, nil
	}

	reps := make([]StubReplacement, 0, len(plan.LockedStubs))
	for _, stub := range plan.LockedStubs {
		rec, gErr := mem.DB().GetFragment(stub.Memory, stub.Seq)
		if gErr != nil {
			return 0, fmt.Errorf("mdsync: load %s#%d for unseal: %w", stub.Memory, stub.Seq, gErr)
		}
		if stub.EHPrefix != "" && len(rec.Ciphertext) > 0 {
			ehFull := strings.ToLower(core.ToHex(core.ComputeEH(rec.Ciphertext)))
			if !strings.HasPrefix(ehFull, strings.ToLower(stub.EHPrefix)) {
				return 0, fmt.Errorf("mdsync: ciphertext eh mismatch on %s#%d (want prefix %s)", stub.Memory, stub.Seq, stub.EHPrefix)
			}
		}
		plain, ok := mem.OpenLocalFragmentPreview(ctx, rec)
		if !ok {
			return 0, fmt.Errorf("mdsync: failed to decrypt %s#%d during unseal", stub.Memory, stub.Seq)
		}
		reps = append(reps, StubReplacement{
			StartByte:   stub.StartByte,
			EndByte:     stub.EndByte,
			Replacement: FormatUnsealedOnlyMeBlock(plain),
		})
	}

	restored := ApplyStubReplacements(rawBytes, reps)
	if err := atomic.WriteFile(absPath, bytes.NewReader(restored)); err != nil {
		return 0, err
	}
	return len(reps), nil
}

// StartWatcher runs an initial SyncAll pass and watches `.md` planning files via fsnotify with
// per-path quiet-settle coalescing until ctx is cancelled.
func (e *Engine) StartWatcher(ctx context.Context, onError func(error)) (func() error, error) {
	if _, err := e.SyncAll(ctx); err != nil && onError != nil {
		onError(err)
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := addWatchDirs(e.rootDir, watcher); err != nil {
		_ = watcher.Close()
		return nil, err
	}

	watchCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		e.runWatchLoop(watchCtx, watcher, onError)
	}()

	var once sync.Once
	stopFn := func() error {
		var closeErr error
		once.Do(func() {
			cancel()
			closeErr = watcher.Close()
			wg.Wait()
		})
		return closeErr
	}
	return stopFn, nil
}

func addWatchDirs(rootDir string, w *fsnotify.Watcher) error {
	skipDirs := map[string]bool{
		".git": true, "node_modules": true, "vendor": true, ".nektar": true,
		"dist": true, "build": true, "ui_dist": true, ".backup-tmp": true,
	}
	return filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil //nolint:nilerr // skip unreadable subdirectories while watching workspace
		}
		if p != rootDir && skipDirs[strings.ToLower(d.Name())] {
			return filepath.SkipDir
		}
		_ = w.Add(p)
		return nil
	})
}

func (e *Engine) scheduleDebouncedWatchSync(
	ctx context.Context,
	timerMu *sync.Mutex,
	timers map[string]*time.Timer,
	path string,
	onError func(error),
) {
	ext := strings.ToLower(filepath.Ext(path))
	if (ext != ".md" && ext != ".mdx") || strings.HasSuffix(path, ".nektar.lock") {
		return
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return
	}
	timerMu.Lock()
	defer timerMu.Unlock()
	if old, ok := timers[absPath]; ok {
		old.Stop()
	}
	timers[absPath] = time.AfterFunc(e.settleDelay, func() {
		if ctx.Err() != nil {
			return
		}
		if _, sErr := e.SyncFile(ctx, absPath); sErr != nil && !os.IsNotExist(sErr) && onError != nil {
			onError(sErr)
		}
	})
}

func (e *Engine) runWatchLoop(ctx context.Context, watcher *fsnotify.Watcher, onError func(error)) {
	var timerMu sync.Mutex
	timers := make(map[string]*time.Timer)
	defer func() {
		timerMu.Lock()
		for _, tm := range timers {
			tm.Stop()
		}
		timerMu.Unlock()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-watcher.Events:
			if !ok {
				return
			}
			if ev.Has(fsnotify.Write) || ev.Has(fsnotify.Create) || ev.Has(fsnotify.Rename) {
				e.scheduleDebouncedWatchSync(ctx, &timerMu, timers, ev.Name, onError)
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			if onError != nil && err != nil {
				onError(err)
			}
		}
	}
}
