package engine

import (
	"context"
	"errors"
	"testing"
	"time"
)

func toggleFixture(t *testing.T) (*testHarness, string) {
	t.Helper()
	h := newHarness(t)
	ctx := t.Context()
	_, err := h.eng.UpsertPublicPost(ctx, UpsertPublicPostParams{Slug: "letter", Title: "试读", ContentMarkdown: "本机演练", PublishOnRelease: true}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	target, err := h.eng.CreatePublishTarget(ctx, CreatePublishTargetParams{
		Kind: PublishTargetCustomWebhook, Label: "模拟", EndpointURL: "http://127.0.0.1:18091/local", Enabled: true, AllowInsecure: true,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	// Prepare a pending job without allowing a network request.
	h.eng.publicPublisher = nil
	state, err := h.eng.SimulatePublicReleaseDebug(ctx, false, "owner-1")
	if err != nil || state.ExternalJobsQueued != 1 || len(state.Jobs) != 1 || state.Jobs[0].Status != PublishJobPending {
		t.Fatalf("pending fixture missing: %v", err)
	}
	return h, target.ID
}

func toggleTarget(ctx context.Context, h *testHarness, id string, enable bool) error {
	_, err := h.eng.UpdatePublishTarget(ctx, id, UpdatePublishTargetParams{Enabled: &enable, AllowInsecure: true}, "owner-1")
	return err
}

func TestDisablePublicationCancelsUnsentAtomically(t *testing.T) {
	h, id := toggleFixture(t)
	ctx := t.Context()
	calls := 0
	h.eng.SetPublicPublisher(publicationFunc(func(context.Context, PublishRequest) (*PublishResult, error) {
		calls++
		return &PublishResult{}, nil
	}))
	if _, err := h.st.DB().Exec(`CREATE TRIGGER fail_toggle_audit BEFORE INSERT ON audit_events WHEN NEW.event_type='PUBLISH_TARGET_UPDATED' BEGIN SELECT RAISE(ABORT,'test'); END`); err != nil {
		t.Fatal(err)
	}
	if err := toggleTarget(ctx, h, id, false); err == nil {
		t.Fatal("missing audit must roll back both updates")
	}
	list, err := h.eng.ListPublishTargets(ctx)
	if err != nil || len(list) != 1 || !list[0].Enabled {
		t.Fatal("platform disable partially committed")
	}
	jobs, err := h.eng.ListPublishJobs(ctx, 1)
	if err != nil || len(jobs) != 1 || jobs[0].Status != PublishJobPending {
		t.Fatal("queue cancellation partially committed")
	}
	if _, err := h.st.DB().Exec("DROP TRIGGER fail_toggle_audit"); err != nil {
		t.Fatal(err)
	}
	if err := toggleTarget(ctx, h, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.TestPublishTarget(ctx, id, "owner-1"); !errors.Is(err, ErrPublishTargetDisabled) {
		t.Fatal("disabled platform allowed a test")
	}
	if err := toggleTarget(ctx, h, id, true); err != nil {
		t.Fatal(err)
	}
	n, err := h.eng.ProcessPublicPublishJobsOnce(ctx)
	if err != nil || n != 0 || calls != 0 {
		t.Fatal("an old publication ran after reactivation")
	}
	jobs, err = h.eng.ListPublishJobs(ctx, 1)
	if err != nil || len(jobs) != 1 || jobs[0].Status != PublishJobCancelled {
		t.Fatal("cancelled job revived")
	}
}

func TestDisablePublicationStopsRetries(t *testing.T) {
	h, id := toggleFixture(t)
	ctx := t.Context()
	calls := 0
	h.eng.SetPublicPublisher(publicationFunc(func(context.Context, PublishRequest) (*PublishResult, error) {
		calls++
		return nil, errors.New("simulated rejection")
	}))
	if n, err := h.eng.ProcessPublicPublishJobsOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first attempt: n=%d err=%v", n, err)
	}
	jobs, err := h.eng.ListPublishJobs(ctx, 1)
	if err != nil || len(jobs) != 1 || jobs[0].Status != PublishJobFailedRetrying {
		t.Fatal("expected retry")
	}
	for _, enable := range []bool{false, true} {
		if err := toggleTarget(ctx, h, id, enable); err != nil {
			t.Fatal(err)
		}
	}
	h.clk.Advance(24 * time.Hour)
	if n, err := h.eng.ProcessPublicPublishJobsOnce(ctx); err != nil || n != 0 || calls != 1 {
		t.Fatal("cancelled retry dispatched")
	}
}

func TestDisablePublicationPreservesLateReceipt(t *testing.T) {
	for _, result := range []string{PublishJobPublished, PublishJobCancelled} {
		t.Run(result, func(t *testing.T) {
			h, id := toggleFixture(t)
			ctx := t.Context()
			calls := 0
			h.eng.SetPublicPublisher(publicationFunc(func(context.Context, PublishRequest) (*PublishResult, error) {
				calls++
				if err := toggleTarget(ctx, h, id, false); err != nil {
					t.Fatal(err)
				}
				if err := toggleTarget(ctx, h, id, true); !errors.Is(err, ErrPublishTargetBusy) {
					t.Fatalf("must wait for receipt: %v", err)
				}
				if result == PublishJobCancelled {
					return nil, errors.New("timeout")
				}
				return &PublishResult{ExternalURL: "https://example.invalid/letter"}, nil
			}))
			if n, err := h.eng.ProcessPublicPublishJobsOnce(ctx); err != nil || n != 1 {
				t.Fatalf("receipt: n=%d err=%v", n, err)
			}
			jobs, err := h.eng.ListPublishJobs(ctx, 1)
			if err != nil || len(jobs) != 1 || jobs[0].Status != result {
				t.Fatalf("unexpected late receipt, want %s: %+v %v", result, jobs, err)
			}
			if err := toggleTarget(ctx, h, id, true); err != nil {
				t.Fatal(err)
			}
			h.clk.Advance(time.Hour)
			if n, err := h.eng.ProcessPublicPublishJobsOnce(ctx); err != nil || n != 0 || calls != 1 {
				t.Fatal("duplicate dispatch")
			}
		})
	}
}
