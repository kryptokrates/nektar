package mdsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/gofrs/flock"
	"github.com/natefinch/atomic"

	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
)

const (
	vaultJournalMagic    = "NKTVJ01\n"
	maxJournalEntryBytes = 4 << 20 // 4 MiB max per journal frame
	vaultJournalKeyID    = "vault-journal-v1"
)

var vaultJournalProtocol = sdkwallet.Protocol{
	SecurityLevel: sdkwallet.SecurityLevelEveryAppAndCounterparty,
	Protocol:      "nektar backup",
}

// VaultJournalEntry is one BRC-42 encrypted pre-scrub recovery record appended and fsynced
// to `vault-journal.nktvault` before any `[!ONLY-ME]` block is scrubbed off disk.
type VaultJournalEntry struct {
	Memory          string `json:"memory"`
	Seq             int64  `json:"seq"`
	SectionPath     string `json:"sectionPath"`
	RelPath         string `json:"relPath"`
	PlaintextSHA256 string `json:"plaintextSha256"`
	CiphertextEH    string `json:"ciphertextEh,omitempty"`
	Plaintext       string `json:"plaintext"`
	CreatedAt       int64  `json:"createdAt"`
}

// AppendVaultJournal seals entry via BRC-42 self-encryption and durably appends + fsyncs it
// to every target path in journalPaths under cross-process advisory file locking.
func AppendVaultJournal(ctx context.Context, w sdkwallet.Interface, journalPaths []string, entry VaultJournalEntry) error {
	if w == nil {
		return errors.New("mdsync: BRC-100 wallet required for pre-scrub vault journal encryption")
	}
	if len(journalPaths) == 0 {
		return errors.New("mdsync: at least one vault journal path is required before scrubbing disk")
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = time.Now().Unix()
	}
	sum := sha256.Sum256([]byte(entry.Plaintext))
	entry.PlaintextSHA256 = hex.EncodeToString(sum[:])

	rawJSON, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("mdsync: marshal vault journal entry: %w", err)
	}
	defer clear(rawJSON)

	encRes, err := w.Encrypt(ctx, sdkwallet.EncryptArgs{
		ProtocolID:   vaultJournalProtocol,
		KeyID:        vaultJournalKeyID,
		Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeSelf},
		Plaintext:    rawJSON,
	}, chain.Originator)
	if err != nil || encRes == nil || len(encRes.Ciphertext) == 0 {
		return fmt.Errorf("mdsync: BRC-42 encrypt vault journal entry: %w", err)
	}
	if len(encRes.Ciphertext) > maxJournalEntryBytes {
		return fmt.Errorf("mdsync: encrypted vault journal entry exceeds %d bytes", maxJournalEntryBytes)
	}

	var frame bytes.Buffer
	frame.WriteString(vaultJournalMagic)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(encRes.Ciphertext))) //nolint:gosec // G115: len(encRes.Ciphertext) is verified <= maxJournalEntryBytes (4 MiB) above
	frame.Write(lenBuf[:])
	frame.Write(encRes.Ciphertext)
	frameBytes := frame.Bytes()

	seen := make(map[string]bool, len(journalPaths))
	wrote := 0
	for _, rawPath := range journalPaths {
		cleanPath := strings.TrimSpace(rawPath)
		if cleanPath == "" {
			continue
		}
		absPath, aErr := filepath.Abs(cleanPath)
		if aErr != nil {
			return fmt.Errorf("mdsync: resolve journal path %s: %w", cleanPath, aErr)
		}
		if seen[absPath] {
			continue
		}
		seen[absPath] = true
		if err := appendAndSyncJournalFrame(ctx, absPath, frameBytes); err != nil {
			return err
		}
		wrote++
	}
	if wrote == 0 {
		return errors.New("mdsync: no valid vault journal path resolved")
	}
	return nil
}

func appendAndSyncJournalFrame(ctx context.Context, journalPath string, frame []byte) error {
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o700); err != nil {
		return fmt.Errorf("mdsync: mkdir journal dir: %w", err)
	}
	fl := flock.New(journalPath + ".lock")
	locked, lErr := fl.TryLockContext(ctx, 25*time.Millisecond)
	if lErr != nil || !locked {
		return fmt.Errorf("mdsync: lock vault journal %s: %w", journalPath, lErr)
	}
	defer func() { _ = fl.Unlock() }()

	f, err := os.OpenFile(journalPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // operator-configured journal path
	if err != nil {
		return fmt.Errorf("mdsync: open vault journal %s: %w", journalPath, err)
	}
	_ = core.HardenSecretFileACL(journalPath)

	n, wErr := f.Write(frame)
	if wErr != nil {
		_ = f.Close()
		return fmt.Errorf("mdsync: write vault journal %s: %w", journalPath, wErr)
	}
	if n != len(frame) {
		_ = f.Close()
		return fmt.Errorf("mdsync: short write to vault journal %s", journalPath)
	}
	if sErr := f.Sync(); sErr != nil {
		_ = f.Close()
		return fmt.Errorf("mdsync: fsync vault journal %s: %w", journalPath, sErr)
	}
	if cErr := f.Close(); cErr != nil {
		return fmt.Errorf("mdsync: close vault journal %s: %w", journalPath, cErr)
	}
	return nil
}

// ReadVaultJournal decrypts and verifies every BRC-42 sealed record in journalPath for bare-metal recovery.
func ReadVaultJournal(ctx context.Context, w sdkwallet.Interface, journalPath string) ([]VaultJournalEntry, error) {
	if w == nil {
		return nil, errors.New("mdsync: BRC-100 wallet required to decrypt vault journal")
	}
	f, err := os.Open(journalPath) //nolint:gosec // explicit operator recovery path
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var entries []VaultJournalEntry
	magicBytes := []byte(vaultJournalMagic)
	hdrBuf := make([]byte, len(magicBytes)+4)

	for {
		_, rErr := io.ReadFull(f, hdrBuf)
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			return nil, fmt.Errorf("mdsync: truncated vault journal header: %w", rErr)
		}
		if !bytes.Equal(hdrBuf[:len(magicBytes)], magicBytes) {
			return nil, errors.New("mdsync: invalid vault journal magic header")
		}
		ctLen := binary.BigEndian.Uint32(hdrBuf[len(magicBytes):])
		if ctLen == 0 || ctLen > maxJournalEntryBytes {
			return nil, fmt.Errorf("mdsync: invalid vault journal frame size %d", ctLen)
		}
		ct := make([]byte, ctLen)
		if _, err := io.ReadFull(f, ct); err != nil {
			return nil, fmt.Errorf("mdsync: truncated vault journal ciphertext: %w", err)
		}
		decRes, dErr := w.Decrypt(ctx, sdkwallet.DecryptArgs{
			ProtocolID:   vaultJournalProtocol,
			KeyID:        vaultJournalKeyID,
			Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeSelf},
			Ciphertext:   ct,
		}, chain.Originator)
		if dErr != nil || decRes == nil {
			return nil, fmt.Errorf("mdsync: decrypt vault journal frame: %w", dErr)
		}
		var entry VaultJournalEntry
		if uErr := json.Unmarshal(decRes.Plaintext, &entry); uErr != nil {
			return nil, fmt.Errorf("mdsync: decode vault journal JSON: %w", uErr)
		}
		sum := sha256.Sum256([]byte(entry.Plaintext))
		if !strings.EqualFold(entry.PlaintextSHA256, hex.EncodeToString(sum[:])) {
			return nil, fmt.Errorf("mdsync: vault journal SHA-256 mismatch on %s#%d", entry.Memory, entry.Seq)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// UnsealFileFromVaultJournal restores `[!LOCKED]` stubs in targetPath back to `> [!ONLY-ME]` blocks
// using ONLY an operator's BRC-100 wallet and `vault-journal.nktvault` (zero SQLite database required).
func UnsealFileFromVaultJournal(ctx context.Context, w sdkwallet.Interface, journalPath, targetPath string) (int, error) {
	entries, err := ReadVaultJournal(ctx, w, journalPath)
	if err != nil {
		return 0, err
	}
	absPath, err := filepath.Abs(strings.TrimSpace(targetPath))
	if err != nil {
		return 0, err
	}
	lockPath := absPath + ".nektar.lock"
	fl := flock.New(lockPath)
	locked, lErr := fl.TryLockContext(ctx, 25*time.Millisecond)
	if lErr != nil || !locked {
		return 0, fmt.Errorf("mdsync: lock %s for journal unseal: %w", absPath, lErr)
	}
	defer func() {
		_ = fl.Unlock()
		_ = os.Remove(lockPath)
	}()

	rawBytes, err := os.ReadFile(absPath) //nolint:gosec // explicit operator bare-metal recovery path
	if err != nil {
		return 0, err
	}
	plan := ParseMarkdownPlan(filepath.Base(absPath), rawBytes)
	if len(plan.LockedStubs) == 0 {
		return 0, nil
	}

	reps := make([]StubReplacement, 0, len(plan.LockedStubs))
	for _, stub := range plan.LockedStubs {
		matched, ok := matchVaultJournalStub(entries, stub)
		if !ok {
			return 0, fmt.Errorf("mdsync: no matching entry in %s for %s#%d (eh:%s)", journalPath, stub.Memory, stub.Seq, stub.EHPrefix)
		}
		reps = append(reps, StubReplacement{
			StartByte:   stub.StartByte,
			EndByte:     stub.EndByte,
			Replacement: FormatUnsealedOnlyMeBlock(matched.Plaintext),
		})
	}
	restored := ApplyStubReplacements(rawBytes, reps)
	if err := atomic.WriteFile(absPath, bytes.NewReader(restored)); err != nil {
		return 0, err
	}
	return len(reps), nil
}

func matchVaultJournalStub(entries []VaultJournalEntry, stub LockedStub) (VaultJournalEntry, bool) {
	wantEH := strings.ToLower(strings.TrimSpace(stub.EHPrefix))
	// 1. Exact (memory, seq) match with optional ciphertext EH prefix verification.
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Memory != stub.Memory || e.Seq != stub.Seq {
			continue
		}
		if wantEH != "" && e.CiphertextEH != "" && !strings.HasPrefix(strings.ToLower(e.CiphertextEH), wantEH) {
			continue
		}
		return e, true
	}
	// 2. Fallback: match by unique ciphertext EH prefix if seq numbers shifted after replay.
	if wantEH != "" {
		for i := len(entries) - 1; i >= 0; i-- {
			if strings.HasPrefix(strings.ToLower(entries[i].CiphertextEH), wantEH) {
				return entries[i], true
			}
		}
	}
	return VaultJournalEntry{}, false
}
