package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yi-nology/jumpserver-exec/biz/model/jmsexec"
	"github.com/yi-nology/jumpserver-exec/internal/service/policy"
	"github.com/yi-nology/jumpserver-kit/model/jms"
	"github.com/yi-nology/jumpserver-kit/pkg/jmsapi"
	"github.com/yi-nology/jumpserver-kit/pkg/reg"
	"github.com/yi-nology/jumpserver-kit/pkg/testsupport"
)

// effectiveTimeout is the sweep's per-command timeout, and it answers to the
// same 600s ceiling commandTimeout does: the multiplication by time.Second
// happens after the clamp, so a huge ask cannot wrap into a negative (or a
// tiny positive) duration.
func TestEffectiveTimeoutClampsAtTheCeiling(t *testing.T) {
	cases := []struct {
		name string
		want int
		got  int
	}{
		{"unset uses the default", 0, defaultTimeoutSeconds},
		{"a negative ask is the unset case", -5, defaultTimeoutSeconds},
		{"an in-range ask passes through", 30, 30},
		{"the boundary itself is allowed", maxCommandSeconds, maxCommandSeconds},
		{"one over the ceiling clamps", maxCommandSeconds + 1, maxCommandSeconds},
		{"the duration-wrap point clamps", 9223372037, maxCommandSeconds},
		{"the wrap-to-tiny-positive point clamps", 18446744074, maxCommandSeconds},
		{"int64 overflow territory clamps", 9223372036854775807, maxCommandSeconds},
	}
	for _, c := range cases {
		if got := effectiveTimeout(c.want); got != c.got {
			t.Errorf("%s: effectiveTimeout(%d) = %d, want %d", c.name, c.want, got, c.got)
		}
	}
}

// The inventory walks every page and reports when the bastion says there are
// more assets than the walk could actually read: a silent window is how a
// sweep misses machines without anybody knowing.
func TestInventoryReportsRowsTheBastionSaidExistButWereNotRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// The server says the collection holds 5 assets but always answers
		// with the same 2 rows (ignoring offset): the walk cannot read the
		// remaining 3, and the answer has to say so.
		_, _ = fmt.Fprint(w, "{\"count\":5,\"results\":["+
			"{\"id\":\"id-a\",\"name\":\"a-ok\",\"address\":\"10.0.0.1\",\"connectivity\":\"ok\",\"platform\":{\"name\":\"Linux\"}},"+
			"{\"id\":\"id-b\",\"name\":\"b-ok\",\"address\":\"10.0.0.2\",\"connectivity\":\"ok\",\"platform\":{\"name\":\"Linux\"}}]}")
	}))
	t.Cleanup(srv.Close)
	c := jmsapi.New(jmsapi.Options{BaseURL: srv.URL, Token: "t", HTTPClient: srv.Client()})
	cs := testsupport.NewSession(t, "inventory-truncated", reg.Options{Policy: policy.Table},
		func(r *reg.Registry) { RegisterInventoryTools(r, c) })

	out := testsupport.CallToolJSON(t, cs, "jmsx_inventory", map[string]any{})
	truncated, _ := out["truncated"].(bool)
	if !truncated {
		t.Fatalf("truncated = %v, want true when the server reports 5 assets and only 2 could be read: %v", out["truncated"], out)
	}
	note, _ := out["note"].(string)
	if !strings.Contains(note, "5") || !strings.Contains(note, "2") {
		t.Fatalf("note = %q, want it to name the 5 reported and the 2 read", note)
	}
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %d, want the 2 rows that were read", len(items))
	}
}

// jmsx_exec has one warning field, and three different things can be wrong
// at once: the fallback, the truncation, and an unavailable exit code. All
// three are kept instead of the last one replacing the earlier ones.
func TestCommandWarningsAreAllKept(t *testing.T) {
	warnings := commandWarnings("the token scheme is unavailable", true, -1)
	if len(warnings) != 3 {
		t.Fatalf("warnings = %v, want all three", warnings)
	}
	joined := strings.Join(warnings, "; ")
	for _, want := range []string{"koko terminal", "longer than the terminal window", "exit code unavailable"} {
		if !strings.Contains(joined, want) {
			t.Errorf("joined warning %q is missing %q", joined, want)
		}
	}
	if got := commandWarnings("", false, 0); len(got) != 0 {
		t.Errorf("a clean result carried warnings: %v", got)
	}
}

// A canceled caller must stop the sweep from dispatching the remaining
// assets — both when the feed waits (FeedBudget > 0) and when it does not.
func TestRunSweepStopsWhenTheContextIsCanceled(t *testing.T) {
	for _, budget := range []time.Duration{0, time.Hour} {
		t.Run(fmt.Sprintf("FeedBudget=%s", budget), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			var calls atomic.Int32
			results := runSweep(ctx, []string{"a", "b", "c"}, 1,
				sweepOptions[*jmsexec.HostResult]{FeedBudget: budget},
				func(asset string) *jmsexec.HostResult {
					calls.Add(1)
					return &jmsexec.HostResult{Asset: jms.Opt(asset)}
				})
			if n := calls.Load(); n != 0 {
				t.Fatalf("work ran %d time(s) after the caller canceled", n)
			}
			for i, r := range results {
				if r != nil {
					t.Errorf("result[%d] = %+v, want nil (never attempted)", i, r)
				}
			}
		})
	}
}

// collect_multi must share exec_multi's blank-asset rule: a blank asset name
// is never work and never opens a session.
func TestCollectMultiSkipsBlankAssets(t *testing.T) {
	opts := collectMultiSweepOptions()
	if !opts.SkipBlank {
		t.Fatal("collect_multi sweep must set SkipBlank: true so a blank asset never opens a session")
	}
	var calls atomic.Int32
	results := runSweep(context.Background(), []string{"", "   ", "host-1"}, 1, opts,
		func(asset string) *jmsexec.MatrixRow {
			calls.Add(1)
			return &jmsexec.MatrixRow{Asset: jms.Opt(asset)}
		})
	if n := calls.Load(); n != 1 {
		t.Fatalf("work called %d time(s), want 1 (only host-1)", n)
	}
	if results[0] != nil || results[1] != nil {
		t.Fatalf("blank assets got rows: %+v %+v", results[0], results[1])
	}
	if results[2] == nil {
		t.Fatal("host-1 got no row")
	}
}
