package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

func TestDebugSMTPRejectedBeforeOpeningDatabase(t *testing.T) {
	if os.Getenv("AFTERGLOW_STARTUP_TEST") == "1" {
		os.Args = []string{"afterglow"}
		main()
		return
	}
	path := filepath.Join(t.TempDir(), "must-not-exist.db")
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDebugSMTPRejectedBeforeOpeningDatabase$")
	child.Env = []string{"AFTERGLOW_STARTUP_TEST=1", "AFTERGLOW_DEBUG_WORKBENCH=true", "AFTERGLOW_SMTP_HOST=mail.example.invalid", "AFTERGLOW_DB_PATH=" + path}
	result, err := child.CombinedOutput()
	if err == nil || !strings.Contains(string(result), "AFTERGLOW_SMTP_HOST") {
		t.Fatalf("expected startup rejection, got %v, %q", err, result)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("rejected configuration must not create a database: %v", err)
	}
}

func TestDebugDatabaseBindingSurvivesRestoreAndDoesNotAdoptOldStores(t *testing.T) {
	dir := t.TempDir()
	live, debug := filepath.Join(dir, "legacy.db"), filepath.Join(dir, "local-only.db")
	existing, err := store.Open(live)
	if err != nil {
		t.Fatal(err)
	}
	if err := existing.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err := openServiceStore(live, true); err == nil {
		_ = st.Close()
		t.Fatal("existing unmarked database cannot be used by the workbench")
	}
	service, err := openServiceStore(live, false)
	if err != nil {
		t.Fatal(err)
	}
	if marker, err := hasDebugStoreMarker(service); marker || err != nil {
		t.Fatalf("normal server must never flag an unmarked store: %v %v", marker, err)
	}
	_ = service.Close()

	sandbox, err := openServiceStore(debug, true)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(dir, "restored.db")
	if err := sandbox.BackupTo(t.Context(), copyPath); err != nil {
		t.Fatal(err)
	}
	_ = sandbox.Close()

	for _, path := range []string{debug, copyPath} {
		if st, err := openServiceStore(path, false); err == nil {
			_ = st.Close()
			t.Fatal("production must refuse a workbench database")
		}
		reopened, err := openServiceStore(path, true)
		if err != nil {
			t.Fatal(err)
		}
		_ = reopened.Close()
	}
}

type unexpectedMailer struct{ t *testing.T }

func (m unexpectedMailer) Send(context.Context, engine.MailMessage) (*engine.MailSendResult, error) {
	m.t.Fatal("workbench should not call a real mail provider")
	return nil, nil
}

func TestDebugServiceNeverReportsExternalDelivery(t *testing.T) {
	st, err := openServiceStore(filepath.Join(t.TempDir(), "sandbox.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	eng := serviceEngine(st, engine.RealClock{}, unexpectedMailer{t}, true, true)
	if !eng.UsesMockMail() {
		t.Fatal("workbench must use only the local mailbox")
	}
	ctx := t.Context()
	ch, err := eng.CreateNotificationChannel(ctx, engine.CreateNotifyChannelParams{
		Kind: engine.NotifyKindCustomWebhook, Label: "fixture", EndpointURL: "http://127.0.0.1:1/notify", AllowInsecure: true, Enabled: true,
	}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if res, err := eng.TestNotificationChannel(ctx, ch.ID, "fixture"); res != nil || err == nil || !strings.Contains(err.Error(), "调试模式") {
		t.Fatalf("expected a blocked notification, got %v, %v", res, err)
	}
	target, err := eng.CreatePublishTarget(ctx, engine.CreatePublishTargetParams{
		Kind: engine.PublishTargetCustomWebhook, Label: "fixture", EndpointURL: "http://127.0.0.1:1/publish", AllowInsecure: true, Enabled: true,
	}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if res, err := eng.TestPublishTarget(ctx, target.ID, "fixture"); res != nil || err == nil || !strings.Contains(err.Error(), "调试模式") {
		t.Fatalf("expected blocked external publishing, got %v, %v", res, err)
	}
	channels, err := eng.ListNotificationChannels(ctx)
	if err != nil || len(channels) != 1 || channels[0].LastStatus != "ERROR" {
		t.Fatalf("no success receipt: %v", err)
	}
	publications, err := eng.ListPublishTargets(ctx)
	if err != nil || len(publications) != 1 || publications[0].LastStatus != "ERROR" {
		t.Fatalf("no success receipt: %v", err)
	}
	if live := serviceEngine(st, engine.RealClock{}, unexpectedMailer{t}, false, false); live.UsesMockMail() {
		t.Fatal("normal service should retain its configured provider")
	}
}
