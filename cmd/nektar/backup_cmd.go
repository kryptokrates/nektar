package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/backup"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/protocol"
)

func cmdBackup(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printBackupUsage()
		return nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	subArgs := args[1:]
	switch sub {
	case "now", "create":
		return cmdBackupNow(subArgs)
	case "verify":
		return cmdBackupVerify(subArgs)
	case "restore":
		return cmdBackupRestore(subArgs)
	case "status":
		return cmdBackupStatus(subArgs)
	default:
		printBackupUsage()
		return fmt.Errorf("unknown backup subcommand %q", sub)
	}
}

func printBackupUsage() {
	fmt.Println(`nektar ops backup — BRC-42 envelope-encrypted, WAL-safe state backups

Usage:
  nektar ops backup create  [--out <dir|file.nktbak>] [--include-identity] [--passphrase-env VAR] [--keep 14] [--network testnet|main] [--data-dir <dir>]
  nektar ops backup now     [--out <dir|file.nktbak>] [--include-identity] [--passphrase-env VAR] [--keep 14] [--network testnet|main] [--data-dir <dir>]
  nektar ops backup verify  --file <archive.nktbak> [--network testnet|main] [--data-dir <dir>]
  nektar ops backup restore --file <archive.nktbak> --data-dir <target-dir> [--passphrase-env VAR] [--network testnet|main]
  nektar ops backup status  [--network testnet|main] [--data-dir <dir>]

Environment variables (automated background backups in nektar serve):
  NEKTAR_BACKUP_DIR          Local directory for atomic .nktbak snapshots
  NEKTAR_BACKUP_BSTORE_URL   LightBSV Hub URL for content-addressed CHIRP bstore backups
  NEKTAR_BACKUP_INDEX_PATH   Optional local index path for remote bstore backups
  NEKTAR_BACKUP_INTERVAL     Schedule interval (default 6h)
  NEKTAR_BACKUP_KEEP         Retention count (default 14)`)
}

func cmdBackupNow(args []string) error {
	fs := flag.NewFlagSet("backup create", flag.ContinueOnError)
	outDir := fs.String("out", os.Getenv("NEKTAR_BACKUP_DIR"), "Output directory or .nktbak file path (overrides NEKTAR_BACKUP_DIR / BSTORE)")
	fileFlag := fs.String("file", "", "Explicit .nktbak file path to create")
	includeID := fs.Bool("include-identity", false, "Seal wallet/identity.json inside an Argon2id passphrase slot for bare-metal restore")
	passEnvFlag := fs.String("passphrase-env", "NEKTAR_BACKUP_PASSPHRASE", "Environment variable holding passphrase when --include-identity is set")
	keep := fs.Int("keep", backup.ParseKeepEnv(os.Getenv("NEKTAR_BACKUP_KEEP")), "Number of archives to retain")
	getNet := registerNetworkFlags(fs, "")
	dataDirFlag := fs.String("data-dir", "", "Data directory override")
	if err := fs.Parse(args); err != nil {
		return err
	}
	passphrase := ""
	if *includeID {
		passphrase = strings.TrimSpace(os.Getenv(strings.TrimSpace(*passEnvFlag)))
		if passphrase == "" {
			return fmt.Errorf("backup create --include-identity requires non-empty passphrase in $%s", strings.TrimSpace(*passEnvFlag))
		}
	}

	ctx := context.Background()
	netOverride := getNet()
	explicitFile := strings.TrimSpace(*fileFlag)
	if explicitFile == "" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(*outDir)), ".nktbak") {
		explicitFile = strings.TrimSpace(*outDir)
	}
	if explicitFile == "" && !*includeID {
		if handled, lErr := tryLiveDaemonBackupNow(ctx, *dataDirFlag, netOverride, *outDir, *keep); handled {
			return lErr
		}
	} else if info, alive := detectDaemon(*dataDirFlag, netOverride); alive && info != nil {
		return fmt.Errorf("backup create --file/--include-identity requires stopping the running daemon first (`nektar down`) so wallet/nektar.sqlite locks are quiescent (daemon active at %s)", info.URL)
	}

	rt, err := openRuntime(ctx, netOverride, *dataDirFlag, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	if explicitFile != "" || *includeID {
		dstFile := explicitFile
		if dstFile == "" {
			baseOut := strings.TrimSpace(*outDir)
			if baseOut == "" {
				baseOut = filepath.Join(rt.dataDir, "backups")
			}
			if err := os.MkdirAll(baseOut, 0o700); err != nil {
				return err
			}
			dstFile = backup.NextRevisionedBackupPath(baseOut, rt.mem.Chain().Network(), time.Now())
		} else {
			if err := os.MkdirAll(filepath.Dir(filepath.Clean(dstFile)), 0o700); err != nil { //nolint:gosec // operator-specified local backup output path
				return err
			}
			dstFile = backup.AvoidOverwriteRevisionPath(dstFile)
		}
		manifest, sizeBytes, shaHex, cErr := backup.CreateEncryptedArchiveToFileWithPassphrase(ctx, rt.mem.DB(), rt.mem.Chain(), rt.dataDir, dstFile, passphrase)
		if cErr != nil {
			return cErr
		}
		enc, _ := json.MarshalIndent(map[string]any{
			"ok":              true,
			"file":            dstFile,
			"checksumCard":    backup.ChecksumCardPath(dstFile),
			"sizeBytes":       sizeBytes,
			"sha256":          shaHex,
			"includeIdentity": *includeID,
			"manifest":        manifest,
		}, "", "  ")
		fmt.Println(string(enc))
		return nil
	}

	var sink backup.Sink
	if strings.TrimSpace(*outDir) != "" {
		sink, err = backup.NewLocalDirSink(*outDir)
	} else {
		sink, err = backup.NewSinkFromEnv(rt.mem.Chain().Network())
	}
	if err != nil {
		return err
	}
	if sink == nil {
		defaultDir := filepath.Join(rt.dataDir, "backups")
		sink, err = backup.NewLocalDirSink(defaultDir)
		if err != nil {
			return err
		}
	}

	mgr := backup.NewManager(backup.Config{
		DB:      rt.mem.DB(),
		Port:    rt.mem.Chain(),
		DataDir: rt.dataDir,
		Sink:    sink,
		Keep:    *keep,
	})
	res, err := mgr.BackupNow(ctx)
	if err != nil {
		return err
	}
	enc, _ := json.MarshalIndent(map[string]any{
		"ok":     true,
		"result": res,
		"status": mgr.Status(),
	}, "", "  ")
	fmt.Println(string(enc))
	return nil
}

func tryLiveDaemonBackupNow(ctx context.Context, dataDirFlag, netOverride, outDir string, keep int) (bool, error) {
	info, alive := detectDaemon(dataDirFlag, netOverride)
	if !alive || info == nil {
		return false, nil
	}
	targetDir := strings.TrimSpace(outDir)
	if targetDir != "" {
		runNow := true
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/autonomy/backup/config", map[string]any{
			"dir":    targetDir,
			"keep":   keep,
			"runNow": &runNow,
		})
		if err != nil {
			return true, err
		}
		return true, printJSON(out)
	}
	out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/autonomy/backup", map[string]any{})
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "not configured") && strings.TrimSpace(info.DataDir) != "" {
		runNow := true
		out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/autonomy/backup/config", map[string]any{
			"dir":    filepath.Join(info.DataDir, "backups"),
			"keep":   keep,
			"runNow": &runNow,
		})
	}
	if err != nil {
		return true, err
	}
	return true, printJSON(out)
}

func cmdBackupVerify(args []string) error {
	fs := flag.NewFlagSet("backup verify", flag.ContinueOnError)
	fileFlag := fs.String("file", "", "Path to .nktbak encrypted archive")
	dirFlag := fs.String("dir", "", "Directory containing .nktbak encrypted archives (verifies latest archive)")
	netFlag := fs.String("network", "", "Network override")
	dataDirFlag := fs.String("data-dir", "", "Data directory holding wallet/identity.json (or BSV Desktop mode)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	targetFile := strings.TrimSpace(*fileFlag)
	if targetFile == "" && strings.TrimSpace(*dirFlag) != "" {
		latest, err := findLatestBackupArchiveInDir(strings.TrimSpace(*dirFlag))
		if err != nil {
			return err
		}
		targetFile = latest
	}
	if targetFile == "" && fs.NArg() > 0 {
		targetFile = strings.TrimSpace(fs.Arg(0))
	}
	if targetFile == "" {
		return errors.New("backup verify requires --file <archive.nktbak> or --dir <backups-dir>")
	}

	ctx := context.Background()
	netName := *netFlag
	if netName == "" {
		netName = envOr("NEKTAR_NETWORK", "main")
	}
	dir := *dataDirFlag
	if dir == "" {
		dir = defaultDataDirForNetwork(netName)
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:       netName,
		DataDir:       dir,
		WalletMode:    envOr("NEKTAR_WALLET", "auto"),
		WalletWireURL: envOr("NEKTAR_WALLET_WIRE_URL", "http://127.0.0.1:3321"),
	})
	if err != nil {
		return err
	}
	defer port.Close()

	manifest, err := backup.VerifyArchiveFileForNetwork(ctx, port.WalletInterface(), targetFile, netName)
	if err != nil {
		return err
	}
	enc, _ := json.MarshalIndent(map[string]any{
		"ok":       true,
		"file":     targetFile,
		"manifest": manifest,
	}, "", "  ")
	fmt.Println(string(enc))
	return nil
}

func cmdBackupRestore(args []string) error {
	fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
	fileFlag := fs.String("file", "", "Path to .nktbak encrypted archive")
	inFlag := fs.String("in", "", "Alias for --file")
	passEnvFlag := fs.String("passphrase-env", "NEKTAR_BACKUP_PASSPHRASE", "Environment variable holding bare-metal passphrase (when restoring onto a machine without identity.json)")
	getNet := registerNetworkFlags(fs, "")
	dataDirFlag := fs.String("data-dir", "", "Target data directory to restore into (must not be running)")
	walletDirFlag := fs.String("wallet-dir", "", "Optional directory holding wallet/identity.json if different from --data-dir")
	if err := fs.Parse(args); err != nil {
		return err
	}
	targetFile := strings.TrimSpace(*fileFlag)
	if targetFile == "" {
		targetFile = strings.TrimSpace(*inFlag)
	}
	if targetFile == "" && fs.NArg() > 0 {
		targetFile = strings.TrimSpace(fs.Arg(0))
	}
	if targetFile == "" {
		return errors.New("backup restore requires --file <archive.nktbak>")
	}
	netName := protocol.ResolveEffectiveNetwork(getNet(), "")
	targetDir := strings.TrimSpace(*dataDirFlag)
	if targetDir == "" {
		targetDir = defaultDataDirForNetwork(netName)
	}
	// Fail closed if an active Nektar daemon holds instance.lock on targetDir!
	releaseLock, lockErr := acquireInstanceLock(targetDir, "backup-restore")
	if lockErr != nil {
		return fmt.Errorf("cannot restore into active running data-dir (%s): stop nektar first: %w", targetDir, lockErr)
	}
	defer releaseLock()

	ctx := context.Background()
	if pass := strings.TrimSpace(os.Getenv(strings.TrimSpace(*passEnvFlag))); pass != "" {
		if _, sErr := os.Stat(filepath.Join(targetDir, "wallet", "identity.json")); os.IsNotExist(sErr) {
			manifest, rErr := backup.RestoreArchiveFileWithPassphrase(ctx, targetFile, targetDir, netName, pass)
			if rErr != nil {
				return rErr
			}
			enc, _ := json.MarshalIndent(map[string]any{
				"ok":        true,
				"restored":  targetDir,
				"manifest":  manifest,
				"nextSteps": "Start nektar serve/up normally to verify restored state.",
			}, "", "  ")
			fmt.Println(string(enc))
			return nil
		}
	}
	wDir := strings.TrimSpace(*walletDirFlag)
	if wDir == "" {
		wDir = targetDir
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:       netName,
		DataDir:       wDir,
		WalletMode:    envOr("NEKTAR_WALLET", "auto"),
		WalletWireURL: envOr("NEKTAR_WALLET_WIRE_URL", "http://127.0.0.1:3321"),
	})
	if err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp("", "nektar-restore-stage-*")
	if err != nil {
		_ = port.Close()
		return err
	}
	defer os.RemoveAll(stageDir)

	manifest, err := backup.RestoreArchiveFileForNetwork(ctx, port.WalletInterface(), targetFile, stageDir, netName)
	_ = port.Close()
	if err != nil {
		return err
	}
	for rel := range manifest.Files {
		if rel == "manifest.json" {
			continue
		}
		src := filepath.Join(stageDir, filepath.FromSlash(rel))
		st, sErr := os.Stat(src)
		if sErr != nil || st.IsDir() {
			continue
		}
		dst := filepath.Join(targetDir, filepath.FromSlash(rel))
		if strings.HasPrefix(rel, "hub_modules/") && strings.HasSuffix(rel, "/payments.jsonl") {
			if liveInfo, lErr := os.Stat(dst); lErr == nil && !liveInfo.IsDir() && liveInfo.Size() >= st.Size() {
				continue
			}
		}
		if err := moveRestoredFileAtomic(src, dst, strings.HasSuffix(rel, ".sqlite")); err != nil {
			return err
		}
	}

	enc, _ := json.MarshalIndent(map[string]any{
		"ok":        true,
		"restored":  targetDir,
		"manifest":  manifest,
		"nextSteps": "Start nektar serve/up normally to verify restored state.",
	}, "", "  ")
	fmt.Println(string(enc))
	return nil
}

// moveRestoredFileAtomic removes stale SQLite WAL/SHM sidecars before streaming src into
// <dst>.restore.tmp + fsync + os.Rename so an interrupted restore never leaves a
// half-written database or config file behind (and works across volumes).
func moveRestoredFileAtomic(src, dst string, isSQLite bool) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeReaderAtomic(dst, in, isSQLite)
}

func writeReaderAtomic(dst string, r io.Reader, isSQLite bool) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if isSQLite {
		_ = os.Remove(dst + "-wal")
		_ = os.Remove(dst + "-shm")
	}
	tmp := dst + ".restore.tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func cmdBackupStatus(args []string) error {
	fs := flag.NewFlagSet("backup status", flag.ContinueOnError)
	netFlag := fs.String("network", "", "Network override")
	dataDirFlag := fs.String("data-dir", "", "Data directory override")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	if info, alive := detectDaemon(*dataDirFlag, *netFlag); alive && info != nil {
		out, lErr := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/autonomy/backup/status", nil)
		if lErr != nil {
			return lErr
		}
		return printJSON(out)
	}
	rt, err := openRuntime(ctx, *netFlag, *dataDirFlag, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()

	sink, sinkErr := backup.NewSinkFromEnv(rt.mem.Chain().Network())
	mgr := backup.NewManager(backup.Config{
		DB:       rt.mem.DB(),
		Port:     rt.mem.Chain(),
		DataDir:  rt.dataDir,
		Sink:     sink,
		Interval: backup.ParseIntervalEnv(os.Getenv("NEKTAR_BACKUP_INTERVAL")),
		Keep:     backup.ParseKeepEnv(os.Getenv("NEKTAR_BACKUP_KEEP")),
	})
	out := map[string]any{
		"ok":     sinkErr == nil,
		"status": mgr.Status(),
	}
	if sinkErr != nil {
		out["sinkError"] = sinkErr.Error()
	}
	if sink != nil {
		if list, lErr := sink.List(ctx); lErr == nil {
			out["archives"] = list
		}
	}
	enc, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(enc))
	return nil
}

func findLatestBackupArchiveInDir(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("backup verify --dir %q: %w", dir, err)
	}
	var targetFile string
	var newestMod time.Time
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".nktbak") {
			continue
		}
		fi, iErr := ent.Info()
		if iErr != nil {
			continue
		}
		if targetFile == "" || fi.ModTime().After(newestMod) {
			newestMod = fi.ModTime()
			targetFile = filepath.Join(dir, ent.Name())
		}
	}
	if targetFile == "" {
		return "", fmt.Errorf("backup verify: no .nktbak archives found in %q", dir)
	}
	return targetFile, nil
}
