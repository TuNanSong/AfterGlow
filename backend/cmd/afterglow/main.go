package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/server"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/afterglow-project/afterglow/internal/webui"
)

const backupAEADMagic = "AGBAK001"

func encryptBackupAEAD(plaintext, passphrase []byte) ([]byte, error) {
	if len(passphrase) < 16 {
		return nil, fmt.Errorf("AFTERGLOW_BACKUP_PASSPHRASE must be at least 16 characters")
	}
	salt, err := agcrypto.RandomBytes(agcrypto.SaltSize)
	if err != nil {
		return nil, err
	}
	nonce, err := agcrypto.RandomBytes(agcrypto.AESGCMNonceSize)
	if err != nil {
		return nil, err
	}
	key, err := agcrypto.DeriveArgon2idKey(passphrase, salt, agcrypto.DefaultArgon2idParams())
	if err != nil {
		return nil, err
	}
	defer func() {
		for i := range key {
			key[i] = 0
		}
	}()
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	aad := append([]byte(backupAEADMagic), salt...)
	ct := aead.Seal(nil, nonce, plaintext, aad)
	out := make([]byte, 0, len(backupAEADMagic)+len(salt)+len(nonce)+len(ct))
	out = append(out, backupAEADMagic...)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

func decryptBackupAEAD(blob, passphrase []byte) ([]byte, error) {
	headerLen := len(backupAEADMagic) + agcrypto.SaltSize + agcrypto.AESGCMNonceSize
	if len(blob) < headerLen+agcrypto.AESGCMTagSize {
		return nil, fmt.Errorf("backup file too short or truncated")
	}
	if string(blob[:len(backupAEADMagic)]) != backupAEADMagic {
		return nil, fmt.Errorf("unrecognized backup magic header")
	}
	salt := blob[len(backupAEADMagic) : len(backupAEADMagic)+agcrypto.SaltSize]
	nonce := blob[len(backupAEADMagic)+agcrypto.SaltSize : headerLen]
	ct := blob[headerLen:]
	key, err := agcrypto.DeriveArgon2idKey(passphrase, salt, agcrypto.DefaultArgon2idParams())
	if err != nil {
		return nil, err
	}
	defer func() {
		for i := range key {
			key[i] = 0
		}
	}()
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	aad := append([]byte(backupAEADMagic), salt...)
	return aead.Open(nil, nonce, ct, aad)
}

func isLoopbackAddr(addr string) bool {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	port, pErr := strconv.Atoi(portStr)
	if pErr != nil || port < 1 || port > 65535 {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func readBackupPassphrase(fromStdin bool) ([]byte, error) {
	if fromStdin {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
		if err != nil {
			return nil, fmt.Errorf("read passphrase from stdin: %w", err)
		}
		trimmed := strings.TrimRight(string(raw), "\r\n")
		if len(trimmed) < 16 {
			return nil, fmt.Errorf("backup passphrase from stdin must be at least 16 characters")
		}
		return []byte(trimmed), nil
	}
	pass := os.Getenv("AFTERGLOW_BACKUP_PASSPHRASE")
	if len(pass) < 16 {
		return nil, fmt.Errorf("AFTERGLOW_BACKUP_PASSPHRASE must be at least 16 characters")
	}
	return []byte(pass), nil
}

func runBackupEncrypted(dbPath, outPath string, passFromStdin, allowUninitialized bool) error {
	pass, err := readBackupPassphrase(passFromStdin)
	if err != nil {
		return err
	}
	defer func() {
		for i := range pass {
			pass[i] = 0
		}
	}()
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("source database %q does not exist (refusing to create an empty db on backup): %w", dbPath, err)
	}
	src, err := store.OpenExistingNoMigrate(dbPath)
	if err != nil {
		return fmt.Errorf("open source db: %w", err)
	}
	defer func() { _ = src.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var statusStr string
	if err := src.DB().QueryRowContext(ctx, `SELECT status FROM pulse_state WHERE id = 1`).Scan(&statusStr); err != nil {
		return fmt.Errorf("verify source pulse_state: %w", err)
	}
	if !allowUninitialized && statusStr == string(engine.StatusUninitialized) {
		return fmt.Errorf("refusing to backup UNINITIALIZED database (pass --allow-uninitialized for CI/smoke drills)")
	}

	// Place temporary snapshot alongside the destination (or /data) rather than small 64MiB /tmp tmpfs
	cleanOut := filepath.Clean(strings.TrimSpace(outPath))
	if cleanOut == "" || cleanOut == "." {
		return fmt.Errorf("backup destination path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o700); err != nil {
		return fmt.Errorf("prepare output dir: %w", err)
	}
	tmpDir, err := os.MkdirTemp(filepath.Dir(cleanOut), ".ag-snap-*")
	if err != nil {
		return fmt.Errorf("create temp snapshot dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	_ = os.Chmod(tmpDir, 0o700)

	rawSnap := filepath.Join(tmpDir, "snapshot.db")
	if err := src.BackupTo(ctx, rawSnap); err != nil {
		return fmt.Errorf("snapshot failed: %w", err)
	}
	plain, err := os.ReadFile(rawSnap)
	_ = os.Remove(rawSnap)
	if err != nil {
		return fmt.Errorf("read snapshot: %w", err)
	}
	enc, err := encryptBackupAEAD(plain, pass)
	for i := range plain {
		plain[i] = 0
	}
	if err != nil {
		return fmt.Errorf("encrypt failed: %w", err)
	}
	tmpOut := cleanOut + ".tmp"
	if err := os.WriteFile(tmpOut, enc, 0o600); err != nil {
		return fmt.Errorf("write encrypted backup: %w", err)
	}
	_ = os.Chmod(tmpOut, 0o600)
	if err := os.Rename(tmpOut, cleanOut); err != nil {
		_ = os.Remove(tmpOut)
		return fmt.Errorf("atomic rename: %w", err)
	}
	sum := sha256.Sum256(enc)
	out, _ := json.Marshal(map[string]any{
		"ok":           true,
		"backup_path":  cleanOut,
		"pulse_status": statusStr,
		"aead":         "argon2id-aes-256-gcm",
		"size_bytes":   len(enc),
		"sha256":       hex.EncodeToString(sum[:]),
	})
	fmt.Println(string(out))
	return nil
}

func runDecryptBackup(inPath, outPath string, passFromStdin bool) error {
	pass, err := readBackupPassphrase(passFromStdin)
	if err != nil {
		return err
	}
	defer func() {
		for i := range pass {
			pass[i] = 0
		}
	}()
	cleanOut := filepath.Clean(strings.TrimSpace(outPath))
	if cleanOut == "" || cleanOut == "." {
		return fmt.Errorf("--out is required")
	}
	var blob []byte
	if strings.TrimSpace(inPath) == "-" {
		if passFromStdin {
			return fmt.Errorf("cannot read both --decrypt-backup - and --passphrase-stdin from stdin")
		}
		blob, err = io.ReadAll(os.Stdin)
	} else {
		blob, err = os.ReadFile(strings.TrimSpace(inPath))
	}
	if err != nil {
		return fmt.Errorf("read encrypted input: %w", err)
	}
	plain, err := decryptBackupAEAD(blob, pass)
	if err != nil {
		return fmt.Errorf("AEAD authentication/decryption failed: %w", err)
	}
	if _, statErr := os.Stat(cleanOut); statErr == nil {
		return fmt.Errorf("refusing to overwrite existing destination file %q (move or remove it first)", cleanOut)
	}
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o700); err != nil {
		return fmt.Errorf("prepare out dir: %w", err)
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(cleanOut), ".afterglow-restore-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp output: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temp 0600: %w", err)
	}
	if _, err := tmpFile.Write(plain); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp output: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("fsync temp output: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp output: %w", err)
	}
	if err := os.Rename(tmpPath, cleanOut); err != nil {
		return fmt.Errorf("atomic rename restored db: %w", err)
	}
	cleanupTmp = false
	fmt.Printf("{\"ok\":true,\"restored_path\":%q,\"size_bytes\":%d}\n", cleanOut, len(plain))
	return nil
}

func runVerifyDB(targetPath string, requireInitialized bool) error {
	st, err := store.OpenReadOnly(targetPath)
	if err != nil {
		return fmt.Errorf("open read-only db: %w", err)
	}
	defer func() { _ = st.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := st.IntegrityCheck(ctx); err != nil {
		return fmt.Errorf("integrity check failed: %w", err)
	}
	maxSeq, headHash, err := st.VerifyAuditChain(ctx)
	if err != nil {
		return fmt.Errorf("audit chain failed: %w", err)
	}
	var schemaVer int64
	if err := st.DB().QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&schemaVer); err != nil {
		return fmt.Errorf("schema_migrations missing or unreadable: %w", err)
	}
	var pulseStatus string
	if err := st.DB().QueryRowContext(ctx, `SELECT status FROM pulse_state WHERE id = 1`).Scan(&pulseStatus); err != nil {
		return fmt.Errorf("pulse_state missing or unreadable: %w", err)
	}
	if requireInitialized && pulseStatus == string(engine.StatusUninitialized) {
		return fmt.Errorf("database pulse_state is UNINITIALIZED (empty database rejected)")
	}
	var vaultCount, rcptCount, pubCount int64
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM vault_items WHERE status = 'ACTIVE'`).Scan(&vaultCount); err != nil {
		return fmt.Errorf("query vault_items failed: %w", err)
	}
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM recipients WHERE status = 'ACTIVE'`).Scan(&rcptCount); err != nil {
		return fmt.Errorf("query recipients failed: %w", err)
	}
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM public_legacy_posts WHERE status != 'REVOKED'`).Scan(&pubCount); err != nil {
		return fmt.Errorf("query public_legacy_posts failed: %w", err)
	}
	out, _ := json.Marshal(map[string]any{
		"ok":                true,
		"read_only":         true,
		"integrity":         "ok",
		"schema_version":    schemaVer,
		"pulse_status":      pulseStatus,
		"audit_max_seq":     maxSeq,
		"audit_head_hash":   headHash,
		"active_vault":      vaultCount,
		"active_recipients": rcptCount,
		"public_posts":      pubCount,
	})
	fmt.Println(string(out))
	return nil
}

// Only a freshly created, dedicated workbench may acquire this disabled
// channel marker. It survives SQLite snapshots and restores. Normal service
// databases need no marker, no new schema, and no special upgrade step.
const debugStoreMarker = "afterglow-workbench-only-v1"

func hasDebugStoreMarker(st *store.Store) (bool, error) {
	var marked bool
	err := st.DB().QueryRow(`SELECT EXISTS (SELECT 1 FROM channel_configs WHERE id = ?)`, debugStoreMarker).Scan(&marked)
	return marked, err
}

func openServiceStore(path string, debug bool) (*store.Store, error) {
	fresh := false
	if debug {
		switch {
		case path == ":memory:" || strings.HasPrefix(path, "file::memory:"):
			fresh = true
		case strings.HasPrefix(path, "file:"):
			return nil, fmt.Errorf("调试模式请用独立的数据库文件路径，不使用 SQLite URI")
		default:
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return nil, err
			}
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			switch {
			case err == nil:
				if err := f.Close(); err != nil {
					return nil, err
				}
				fresh = true
			case os.IsExist(err):
				// Inspect before any schema writes. Never adopt an old or live
				// database as a sandbox, even if it has a debug-looking name.
				existing, err := store.OpenReadOnly(path)
				if err != nil {
					return nil, err
				}
				marked, readErr := hasDebugStoreMarker(existing)
				_ = existing.Close()
				if readErr != nil || !marked {
					return nil, fmt.Errorf("无法确认此库为独立调试库，请为 AFTERGLOW_DB_PATH 指定新文件，保留原库")
				}
			default:
				return nil, err
			}
		}
	}
	st, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	if fresh {
		_, err := st.DB().Exec(`INSERT INTO channel_configs (id, kind, label, config_json, enabled, updated_utc)
			VALUES (?, 'MOCK_SMTP', '仅限调试工作台', '{}', 0, ?)`, debugStoreMarker, time.Now().UTC().Format(store.TimeFormatUTC))
		if err != nil {
			_ = st.Close()
			return nil, err
		}
	}
	marked, err := hasDebugStoreMarker(st)
	if err != nil || marked != debug {
		_ = st.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("调试库与正式库不可混用，请检查 AFTERGLOW_DB_PATH")
	}
	return st, nil
}

// Debug time travel should exercise queue and failure handling without ever
// sending a real request. A disabled transport is not a delivery receipt.
type offlineWorkbench struct{}

func (offlineWorkbench) Send(context.Context, engine.NotificationMessage) (*engine.NotificationResult, error) {
	return nil, fmt.Errorf("调试模式已阻止外部通知，未发送")
}
func (offlineWorkbench) Publish(context.Context, engine.PublishRequest) (*engine.PublishResult, error) {
	return nil, fmt.Errorf("调试模式已阻止外部发布，未发送")
}
func (offlineWorkbench) Dispatch(context.Context, engine.WebhookRequest) (*engine.WebhookResult, error) {
	return nil, fmt.Errorf("调试模式已阻止外部 Webhook，未发送")
}
func (offlineWorkbench) PushCheckpoint(context.Context, string, string, engine.AnchorCheckpoint) error {
	return fmt.Errorf("调试模式已停用外部锚点")
}
func (offlineWorkbench) FetchLatest(context.Context, string, string) (*engine.AnchorPeerState, error) {
	return nil, fmt.Errorf("调试模式已停用外部锚点")
}

func serviceEngine(st *store.Store, clk engine.Clock, mailer engine.MailProvider, debug, allowInsecureWebhooks bool) *engine.Engine {
	if debug {
		offline := offlineWorkbench{}
		eng := engine.New(st, clk, &engine.MockSMTPProvider{Store: st, Clock: clk}, offline)
		eng.SetNotificationDispatcher(offline)
		eng.SetPublicPublisher(offline)
		eng.SetWebhookDispatcher(offline)
		return eng
	}
	eng := engine.New(st, clk, mailer, engine.NewHTTPAnchorClientWithPolicy(false))
	if allowInsecureWebhooks {
		eng.SetWebhookDispatcher(engine.NewHTTPWebhookDispatcher(true))
	}
	return eng
}

func main() {
	backupTo := flag.String("backup-to", "", "Create a consistent SQLite online snapshot at destination path and exit")
	backupEncryptedTo := flag.String("backup-encrypted-to", "", "Create a consistent SQLite snapshot encrypted with Argon2id+AES-256-GCM AEAD and exit")
	decryptBackup := flag.String("decrypt-backup", "", "Decrypt an AEAD .agbak backup file (or '-' for stdin) to --out and exit")
	decryptOut := flag.String("out", "", "Destination path for --decrypt-backup")
	passStdin := flag.Bool("passphrase-stdin", false, "Read backup passphrase from stdin instead of AFTERGLOW_BACKUP_PASSPHRASE env")
	allowUninit := flag.Bool("allow-uninitialized", false, "Allow backing up or verifying an UNINITIALIZED database (for CI/smoke tests)")
	verifyDB := flag.String("verify-db", "", "Strictly read-only verification of SQLite integrity, schema, and audit hash chain and exit")
	printLaunchd := flag.Bool("print-launchd", false, "Print a macOS launchd plist for MAC_STANDALONE background hosting and exit")
	flag.Parse()

	addr := getenvDefault("AFTERGLOW_ADDR", "127.0.0.1:8080")
	dbPath := getenvDefault("AFTERGLOW_DB_PATH", "./data/afterglow.db")

	if *printLaunchd {
		printStandaloneLaunchdPlist(addr, dbPath)
		return
	}

	if strings.TrimSpace(*backupTo) != "" {
		st, err := store.OpenExistingNoMigrate(dbPath)
		if err != nil {
			log.Fatalf("afterglow backup: open source db: %v", err)
		}
		defer func() { _ = st.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var statusStr string
		if err := st.DB().QueryRowContext(ctx, `SELECT status FROM pulse_state WHERE id = 1`).Scan(&statusStr); err != nil {
			log.Fatalf("afterglow backup: inspect pulse_state: %v", err)
		}
		if !*allowUninit && statusStr == string(engine.StatusUninitialized) {
			log.Fatalf("afterglow backup: refusing to back up UNINITIALIZED database (pass --allow-uninitialized only for smoke tests)")
		}
		if err := st.BackupTo(ctx, *backupTo); err != nil {
			log.Fatalf("afterglow backup: failed: %v", err)
		}
		fmt.Printf("{\"ok\":true,\"backup_path\":%q}\n", *backupTo)
		return
	}

	if strings.TrimSpace(*backupEncryptedTo) != "" {
		if err := runBackupEncrypted(dbPath, *backupEncryptedTo, *passStdin, *allowUninit); err != nil {
			log.Fatalf("afterglow backup-encrypted: %v", err)
		}
		return
	}

	if strings.TrimSpace(*decryptBackup) != "" {
		if err := runDecryptBackup(*decryptBackup, *decryptOut, *passStdin); err != nil {
			log.Fatalf("afterglow decrypt-backup: %v", err)
		}
		return
	}

	if strings.TrimSpace(*verifyDB) != "" {
		if err := runVerifyDB(*verifyDB, !*allowUninit); err != nil {
			log.Fatalf("afterglow verify-db: %v", err)
		}
		return
	}
	// P0-2 FIX: Safe-by-default — debug workbench is OFF unless explicitly opted in.
	debugMode := strings.EqualFold(getenvDefault("AFTERGLOW_DEBUG_WORKBENCH", "false"), "true")
	trustProxy := strings.EqualFold(getenvDefault("AFTERGLOW_TRUST_PROXY", "false"), "true")
	allowMockSMTP := strings.EqualFold(getenvDefault("AFTERGLOW_ALLOW_MOCK_SMTP", "false"), "true")
	tlsCert := strings.TrimSpace(os.Getenv("AFTERGLOW_TLS_CERT"))
	tlsKey := strings.TrimSpace(os.Getenv("AFTERGLOW_TLS_KEY"))
	webAuthnRPID := strings.TrimSpace(os.Getenv("AFTERGLOW_WEBAUTHN_RP_ID"))
	webAuthnOrigin := strings.TrimSpace(os.Getenv("AFTERGLOW_WEBAUTHN_ORIGIN"))
	publicBaseURL := strings.TrimSpace(os.Getenv("AFTERGLOW_PUBLIC_BASE_URL"))

	// Refuse half-configured TLS (cert without key or key without cert).
	if (tlsCert == "") != (tlsKey == "") {
		log.Fatalf("afterglow: AFTERGLOW_TLS_CERT and AFTERGLOW_TLS_KEY must be set together")
	}

	// Refuse running Debug Workbench on non-loopback interfaces unless explicitly forced for local container testing.
	allowNonLoopbackDebug := strings.EqualFold(getenvDefault("AFTERGLOW_DEBUG_ALLOW_NON_LOOPBACK", "false"), "true")
	if debugMode && !isLoopbackAddr(addr) && !allowNonLoopbackDebug {
		log.Fatalf("afterglow: REFUSING to start with AFTERGLOW_DEBUG_WORKBENCH=true on non-loopback address %q (use 127.0.0.1 or disable debug mode)", addr)
	}

	// Production fail-closed: non-loopback plaintext HTTP without a trusted HTTPS reverse proxy is refused.
	allowPlaintextHTTP := strings.EqualFold(getenvDefault("AFTERGLOW_ALLOW_PLAINTEXT_HTTP", "false"), "true")
	if !debugMode && !isLoopbackAddr(addr) && tlsCert == "" && !trustProxy && !allowPlaintextHTTP {
		log.Fatalf("afterglow: REFUSING plaintext HTTP on non-loopback address %q in production; configure AFTERGLOW_TLS_CERT/KEY or run behind HTTPS reverse proxy with AFTERGLOW_TRUST_PROXY=true", addr)
	}

	// Normalize and validate publicBaseURL in production (falling back to HTTPS AFTERGLOW_WEBAUTHN_ORIGIN only,
	// so MAC_STANDALONE loopback instances using http://localhost:8080 for Passkeys can boot cleanly).
	if !debugMode {
		if publicBaseURL == "" && strings.HasPrefix(strings.ToLower(webAuthnOrigin), "https://") {
			publicBaseURL = webAuthnOrigin
		}
		if publicBaseURL != "" {
			u, uErr := url.Parse(publicBaseURL)
			if uErr != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
				log.Fatalf("afterglow: invalid AFTERGLOW_PUBLIC_BASE_URL %q in production (must be a clean https://<domain> URL)", publicBaseURL)
			}
			publicBaseURL = strings.TrimRight(publicBaseURL, "/")
		}
	}

	smtpHost := strings.TrimSpace(os.Getenv("AFTERGLOW_SMTP_HOST"))
	if debugMode {
		if smtpHost != "" {
			log.Fatalf("afterglow: 调试模式禁止真实 SMTP，请清空 AFTERGLOW_SMTP_HOST 并使用独立调试库")
		}
		dbPath = getenvDefault("AFTERGLOW_DB_PATH", "./data/afterglow-debug.db")
	}
	st, err := openServiceStore(dbPath, debugMode)
	if err != nil {
		log.Fatalf("afterglow: failed to open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	var adjClk *server.AdjustableClock
	var clk engine.Clock = engine.RealClock{}
	if debugMode {
		adjClk = server.NewAdjustableClock()
		clk = adjClk
	}

	// Choose real SMTP in production; allow MockSMTPProvider only in debug mode or explicit opt-in.
	var mailer engine.MailProvider
	if smtpHost != "" {
		smtpUser := strings.TrimSpace(os.Getenv("AFTERGLOW_SMTP_USER"))
		smtpPass := os.Getenv("AFTERGLOW_SMTP_PASS")
		allowAnonSMTP := strings.EqualFold(getenvDefault("AFTERGLOW_SMTP_ALLOW_ANONYMOUS", "false"), "true")
		allowPlaintextSMTP := strings.EqualFold(getenvDefault("AFTERGLOW_SMTP_ALLOW_PLAINTEXT", "false"), "true")
		if !debugMode && !allowAnonSMTP && (smtpUser == "" || strings.TrimSpace(smtpPass) == "") {
			log.Fatalf("afterglow: production SMTP requires both AFTERGLOW_SMTP_USER and AFTERGLOW_SMTP_PASS (or set AFTERGLOW_SMTP_ALLOW_ANONYMOUS=true for unauthenticated local relay)")
		}
		if !debugMode && smtpUser != "" && strings.TrimSpace(smtpPass) == "" {
			log.Fatalf("afterglow: AFTERGLOW_SMTP_USER is set but AFTERGLOW_SMTP_PASS is empty; please fill your SMTP password/auth code")
		}
		smtpFrom := getenvDefault("AFTERGLOW_SMTP_FROM", "afterglow@localhost")
		if err := engine.ValidateSMTPFrom(smtpFrom); err != nil {
			log.Fatalf("afterglow: invalid AFTERGLOW_SMTP_FROM %q: %v", smtpFrom, err)
		}
		mailer = &engine.SMTPProvider{
			Cfg: engine.SMTPConfig{
				Host:           smtpHost,
				Port:           getenvDefault("AFTERGLOW_SMTP_PORT", "587"),
				Username:       smtpUser,
				Password:       smtpPass,
				From:           smtpFrom,
				AllowPlaintext: allowPlaintextSMTP,
			},
		}
	} else if debugMode || allowMockSMTP {
		mailer = &engine.MockSMTPProvider{Store: st, Clock: clk}
		log.Printf("afterglow: running with built-in MockSMTPProvider (messages saved to local mock_mailbox)")
	} else {
		log.Fatalf("afterglow: production mode requires AFTERGLOW_SMTP_HOST (or set AFTERGLOW_DEBUG_WORKBENCH=true for local debugging)")
	}

	allowInsecureWebhooks := debugMode || strings.EqualFold(getenvDefault("AFTERGLOW_ALLOW_INSECURE_WEBHOOKS", "false"), "true")
	eng := serviceEngine(st, clk, mailer, debugMode, allowInsecureWebhooks)
	tokKey, err := loadOrCreateTokenEncKey(dbPath)
	if err != nil {
		log.Fatalf("afterglow: initialize ephemeral token encryption key: %v", err)
	}
	if err := eng.SetTokenEncryptionKey(tokKey); err != nil {
		log.Fatalf("afterglow: configure ephemeral token encryption key: %v", err)
	}
	eng.SetHealthProbeConfig(engine.HealthProbeConfig{
		DBPath:           dbPath,
		PublicBaseURL:    publicBaseURL,
		BackupMarkerPath: strings.TrimSpace(os.Getenv("AFTERGLOW_BACKUP_MARKER")),
		SMTPHost:         smtpHost,
		SMTPPort:         getenvDefault("AFTERGLOW_SMTP_PORT", "587"),
		DebugMode:        debugMode,
	})
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	// Startup anti-rollback reconciliation (fail-closed if enabled anchors detect rollback/fork or are unreachable)
	if rolledBack, err := eng.ReconcileAnchorsOnStartup(ctx); err != nil {
		log.Fatalf("afterglow: startup anchor reconciliation failed fatally: %v", err)
	} else if rolledBack {
		log.Printf("afterglow: WARNING startup anchor reconciliation froze system into PAUSED_ANOMALY")
	}

	ps, err := eng.GetPulseState(ctx)
	if err != nil {
		log.Fatalf("afterglow: read pulse state: %v", err)
	}
	bootToken := strings.TrimSpace(os.Getenv("AFTERGLOW_BOOTSTRAP_TOKEN"))
	if bootToken != "" && !debugMode {
		if len(bootToken) < 16 || strings.ContainsAny(bootToken, "<> \t\r\n") || strings.Contains(strings.ToLower(bootToken), "replace-with") {
			log.Fatalf("afterglow: invalid AFTERGLOW_BOOTSTRAP_TOKEN (must be at least 16 non-whitespace chars without placeholder brackets < >)")
		}
	}
	if ps.Status == engine.StatusUninitialized && bootToken == "" {
		raw, err := agcrypto.RandomBytes(18)
		if err != nil {
			log.Fatalf("afterglow: generate bootstrap token: %v", err)
		}
		bootToken = "AGBOOT-" + agcrypto.EncodeBase64URL(raw)
		log.Printf("================================================================")
		log.Printf("Afterglow 首次初始化一次性令牌 (BOOTSTRAP_TOKEN):")
		log.Printf("  %s", bootToken)
		log.Printf("================================================================")
	}

	staticFS, err := webui.DistFS()
	if err != nil {
		log.Fatalf("afterglow: embed webui: %v", err)
	}

	// A buffered hint wakes the existing worker after a user-initiated drill.
	// Coalesce bursts and retain periodic polling for retries and restarts.
	outboxWake := make(chan struct{}, 1)
	srv := server.New(st, eng, server.Config{
		WakeOutbox: func() {
			select {
			case outboxWake <- struct{}{}:
			default:
			}
		},
		BootstrapToken:        bootToken,
		DebugMode:             debugMode,
		TrustProxy:            trustProxy,
		AllowInsecureWebhooks: allowInsecureWebhooks,
		WebAuthnRPID:          webAuthnRPID,
		WebAuthnOrigin:        webAuthnOrigin,
		PublicBaseURL:         publicBaseURL,
		MaintainerWeChat:      strings.TrimSpace(os.Getenv("AFTERGLOW_MAINTAINER_WECHAT")),
		StaticFS:              staticFS,
		AdjustableClk:         adjClk,
	})

	// Decoupled background workers: state machine Tick runs independently from outbound SMTP & webhook I/O.
	var bgWG sync.WaitGroup
	pushAnchorsAsync := func() {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			aCtx, aCancel := context.WithTimeout(ctx, 25*time.Second)
			defer aCancel()
			if err := eng.PushAnchorCheckpoints(aCtx); err != nil {
				log.Printf("afterglow: anchor sync error: %v", err)
			}
		}()
	}

	lastSyncedEpoch := ps.StateEpoch
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				tCtx, tCancel := context.WithTimeout(ctx, 20*time.Second)
				nextPS, err := eng.Tick(tCtx)
				if err != nil {
					log.Printf("afterglow: scheduler tick error: %v", err)
				} else if nextPS != nil && nextPS.StateEpoch != lastSyncedEpoch {
					lastSyncedEpoch = nextPS.StateEpoch
					pushAnchorsAsync()
				}
				tCancel()
			}
		}
	}()
	// Hourly anti-rollback anchor heartbeat so external peers always hold a fresh checkpoint.
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pushAnchorsAsync()
			}
		}
	}()
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-outboxWake:
			}
			if ctx.Err() != nil {
				return
			}
			oCtx, oCancel := context.WithTimeout(ctx, 50*time.Second)
			if _, err := eng.ProcessOutboxOnce(oCtx); err != nil {
				log.Printf("afterglow: outbox worker error: %v", err)
			}
			oCancel()
		}
	}()
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				wCtx, wCancel := context.WithTimeout(ctx, 45*time.Second)
				if _, err := eng.ProcessAgentWebhooksOnce(wCtx); err != nil {
					log.Printf("afterglow: agent webhook worker error: %v", err)
				}
				wCancel()
			}
		}
	}()
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				nCtx, nCancel := context.WithTimeout(ctx, 40*time.Second)
				if _, err := eng.ProcessNotificationDeliveriesOnce(nCtx); err != nil {
					log.Printf("afterglow: notification worker error: %v", err)
				}
				nCancel()
			}
		}
	}()
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		ticker := time.NewTicker(45 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pCtx, pCancel := context.WithTimeout(ctx, 50*time.Second)
				if _, err := eng.ProcessPublicPublishJobsOnce(pCtx); err != nil {
					log.Printf("afterglow: public publish worker error: %v", err)
				}
				pCancel()
			}
		}
	}()
	// Periodic automated health check worker (default every 7 days; checks due state on boot + every 6h)
	healthIntervalHours := 168
	if rawH := strings.TrimSpace(os.Getenv("AFTERGLOW_HEALTH_CHECK_INTERVAL_HOURS")); rawH != "" {
		if parsed, pErr := strconv.Atoi(rawH); pErr == nil && parsed >= 1 && parsed <= 24*90 {
			healthIntervalHours = parsed
		}
	}
	healthInterval := time.Duration(healthIntervalHours) * time.Hour
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		runOnce := func() {
			hCtx, hCancel := context.WithTimeout(ctx, 60*time.Second)
			if report, ran, err := eng.RunPeriodicHealthCheckIfDue(hCtx, healthInterval); err != nil {
				log.Printf("afterglow: periodic health check error: %v", err)
			} else if ran && report != nil {
				log.Printf("afterglow: periodic health check completed (status=%s, items=%d)", report.OverallStatus, len(report.Items))
			}
			hCancel()
		}
		// Give server 2 minutes after boot to finish startup, then run due check and re-check every 6 hours.
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
			runOnce()
		}
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       180 * time.Second,
		WriteTimeout:      180 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	serveErrCh := make(chan error, 1)
	go func() {
		if tlsCert != "" && tlsKey != "" {
			log.Printf("Afterglow %s listening on https://%s (debug_workbench=%v)", server.AppVersion, addr, debugMode)
			if err := httpServer.ListenAndServeTLS(tlsCert, tlsKey); err != nil && err != http.ErrServerClosed {
				serveErrCh <- err
			}
		} else {
			log.Printf("Afterglow %s listening on http://%s (debug_workbench=%v)", server.AppVersion, addr, debugMode)
			if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				serveErrCh <- err
			}
		}
	}()

	var fatalServeErr error
	select {
	case <-ctx.Done():
		log.Printf("afterglow: shutting down gracefully...")
	case fatalServeErr = <-serveErrCh:
		log.Printf("afterglow: http server error: %v; shutting down gracefully...", fatalServeErr)
		cancel()
	}
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	_ = httpServer.Shutdown(shutCtx)

	workersDone := make(chan struct{})
	go func() {
		bgWG.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-time.After(15 * time.Second):
		log.Printf("afterglow: timed out waiting for background workers; closing database")
	}
	if fatalServeErr != nil {
		_ = st.Close()
		os.Exit(1)
	}
}

func getenvDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// loadOrCreateTokenEncKey loads a 32-byte AES-256-GCM key for encrypting ephemeral outbox
// tokens outside SQLite. Priority: AFTERGLOW_TOKEN_ENC_KEY env (hex/base64url) -> sibling
// 0600 keyfile (<dbPath>.token.key) -> auto-generate into that 0600 keyfile.
func loadOrCreateTokenEncKey(dbPath string) ([]byte, error) {
	if rawEnv := strings.TrimSpace(os.Getenv("AFTERGLOW_TOKEN_ENC_KEY")); rawEnv != "" {
		if b, err := hex.DecodeString(rawEnv); err == nil && len(b) == 32 {
			return b, nil
		}
		if b, err := agcrypto.DecodeBase64URL(rawEnv); err == nil && len(b) == 32 {
			return b, nil
		}
		return nil, fmt.Errorf("AFTERGLOW_TOKEN_ENC_KEY must be 32 bytes in hex (64 chars) or base64url")
	}
	if dbPath == "" || dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:") {
		return agcrypto.RandomBytes(32)
	}
	keyPath := dbPath + ".token.key"
	if info, sErr := os.Stat(keyPath); sErr == nil {
		if info.Mode().Perm()&0o077 != 0 {
			if cErr := os.Chmod(keyPath, 0o600); cErr != nil {
				return nil, fmt.Errorf("token key file %s has overly permissive mode %04o and chmod 0600 failed: %w", keyPath, info.Mode().Perm(), cErr)
			}
		}
		existing, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(string(existing))
		if b, dErr := agcrypto.DecodeBase64URL(trimmed); dErr == nil && len(b) == 32 {
			return b, nil
		}
		return nil, fmt.Errorf("corrupted token key file %s", keyPath)
	} else if !os.IsNotExist(sErr) {
		return nil, sErr
	}
	key, err := agcrypto.RandomBytes(32)
	if err != nil {
		return nil, err
	}
	encoded := agcrypto.EncodeBase64URL(key) + "\n"
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			if existing, rErr := os.ReadFile(keyPath); rErr == nil {
				if b, dErr := agcrypto.DecodeBase64URL(strings.TrimSpace(string(existing))); dErr == nil && len(b) == 32 {
					return b, nil
				}
			}
		}
		return nil, err
	}
	if _, wErr := f.WriteString(encoded); wErr != nil {
		_ = f.Close()
		return nil, wErr
	}
	if sErr := f.Sync(); sErr != nil {
		_ = f.Close()
		return nil, sErr
	}
	if cErr := f.Close(); cErr != nil {
		return nil, cErr
	}
	return key, nil
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func printStandaloneLaunchdPlist(addr, dbPath string) {
	binPath, err := os.Executable()
	if err != nil || strings.TrimSpace(binPath) == "" {
		binPath = "/usr/local/bin/afterglow"
	}
	if absBin, aErr := filepath.Abs(binPath); aErr == nil {
		binPath = absBin
	}
	home, hErr := os.UserHomeDir()
	if hErr != nil || strings.TrimSpace(home) == "" {
		log.Fatalf("afterglow --print-launchd: cannot resolve user home directory: %v", hErr)
	}
	if strings.TrimSpace(addr) == "" || !isLoopbackAddr(addr) {
		addr = "127.0.0.1:8080"
	}
	resolvedDB := strings.TrimSpace(dbPath)
	if resolvedDB == "" || resolvedDB == "./data/afterglow.db" {
		resolvedDB = filepath.Join(home, ".afterglow", "data", "afterglow.db")
	} else if absDB, aErr := filepath.Abs(resolvedDB); aErr == nil {
		resolvedDB = absDB
	}
	workDir := filepath.Dir(resolvedDB)
	logDir := filepath.Join(home, ".afterglow", "logs")
	stdoutLog := filepath.Join(logDir, "afterglow-server.out.log")
	stderrLog := filepath.Join(logDir, "afterglow-server.err.log")

	// Keep XML comments strictly static (no interpolated paths) so special path characters like "--"
	// can never break XML syntax or inject directives, and apply Umask 0077 (63) to protect BOOTSTRAP_TOKEN logs.
	fmt.Printf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!--
  AfterGlow MAC_STANDALONE LaunchAgent (loopback control plane on 127.0.0.1)
  Install steps:
    1. Create data and log directories with chmod 700 (~/.afterglow/data and ~/.afterglow/logs)
    2. Save this plist to ~/Library/LaunchAgents/io.afterglow.server.plist (chmod 600)
    3. Keep SMTP secrets out of world-readable files; load them inside a 0600 wrapper script or macOS Keychain
    4. Start with: launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/io.afterglow.server.plist
  Optional AC-power daily wake (for long-standby Mac):
    sudo pmset repeat wakeorpoweron MTWRFSU 09:00:00
-->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>io.afterglow.server</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
  </array>
  <key>WorkingDirectory</key>
  <string>%s</string>
  <key>Umask</key>
  <integer>63</integer>
  <key>EnvironmentVariables</key>
  <dict>
    <key>AFTERGLOW_ADDR</key>
    <string>%s</string>
    <key>AFTERGLOW_DB_PATH</key>
    <string>%s</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, xmlEscape(binPath), xmlEscape(workDir), xmlEscape(addr), xmlEscape(resolvedDB), xmlEscape(stdoutLog), xmlEscape(stderrLog))
}
