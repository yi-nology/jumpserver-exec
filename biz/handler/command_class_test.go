package handler

import (
	"testing"

	"github.com/yi-nology/jumpserver-exec/internal/service/policy"
	"github.com/yi-nology/jumpserver-kit/model/jms"
	"github.com/yi-nology/jumpserver-kit/pkg/reg"
	"github.com/yi-nology/jumpserver-kit/pkg/testsupport"
)

// A batch's risk is the worst command in the list — not "DANGEROUS or READ".
//
// The table pins every class the batch can land on: READ-only stays READ, a
// MODIFY anywhere is reported as MODIFY, a command the classifier cannot
// place is never reported as READ, and DANGEROUS always wins because it is
// the class the confirmation gate acts on.
func TestWorstCommandClass(t *testing.T) {
	cases := []struct {
		name     string
		commands []string
		want     jms.CommandClass
	}{
		{
			name:     "no commands answers READ",
			commands: nil,
			want:     jms.CommandClass_READ,
		},
		{
			name:     "a read-only batch stays READ",
			commands: []string{"uptime", "df -h /"},
			want:     jms.CommandClass_READ,
		},
		{
			name:     "a single modifying command is reported as MODIFY",
			commands: []string{"chmod 644 /etc/app.conf"},
			want:     jms.CommandClass_MODIFY,
		},
		{
			name:     "MODIFY outranks READ wherever it sits in the list",
			commands: []string{"uptime", "git push -u origin main", "df -h /"},
			want:     jms.CommandClass_MODIFY,
		},
		{
			name:     "DANGEROUS outranks MODIFY",
			commands: []string{"systemctl restart nginx", "rm -rf /var/lib/x"},
			want:     jms.CommandClass_DANGEROUS,
		},
		{
			name:     "a command the classifier cannot place is not reported as READ",
			commands: []string{"uptime", ""},
			want:     jms.CommandClass_UNKNOWN,
		},
		{
			name:     "UNKNOWN never outranks DANGEROUS — the gate still sees it",
			commands: []string{"", "rm -rf /var/lib/x"},
			want:     jms.CommandClass_DANGEROUS,
		},
	}
	for _, tc := range cases {
		if got := worstCommandClass(tc.commands); got != tc.want {
			t.Errorf("%s: worstCommandClass(%q) = %s, want %s", tc.name, tc.commands, got, tc.want)
		}
	}
}

// The dry run is the contract that says "classify the commands": for a batch
// containing a MODIFY command the answer has to say MODIFY, exactly as
// jmsx_exec says MODIFY for the same command on its own. Before the fix both
// jmsx_run and jmsx_collect answered READ for these batches.
func TestDryRunReportsTheWorstClassOfABatch(t *testing.T) {
	cs := testsupport.NewSession(t, "batch-risk-dryrun", reg.Options{Policy: policy.Table},
		func(r *reg.Registry) { RegisterTransferTools(r, mustLoad(t), nil) })

	cases := []struct {
		name         string
		tool         string
		args         map[string]any
		wantRisk     string
		wantWouldRun bool
		wantBlocked  bool
	}{
		{
			name: "jmsx_run: a batch with a modifying command rehearses as MODIFY",
			tool: "jmsx_run",
			args: map[string]any{
				"asset":    "10.0.0.1",
				"commands": []string{"uptime", "chmod 644 /etc/app.conf"},
				"dry_run":  true,
			},
			wantRisk:     "MODIFY",
			wantWouldRun: true,
		},
		{
			name: "jmsx_run: a destructive command still outranks the modifying one",
			tool: "jmsx_run",
			args: map[string]any{
				"asset":    "10.0.0.1",
				"commands": []string{"chmod 644 /etc/app.conf", "rm -rf /var/lib/x"},
				"dry_run":  true,
			},
			wantRisk:     "DANGEROUS",
			wantWouldRun: false,
			wantBlocked:  true,
		},
		{
			name: "jmsx_run: a read-only batch stays READ",
			tool: "jmsx_run",
			args: map[string]any{
				"asset":    "10.0.0.1",
				"commands": []string{"uptime", "df -h /"},
				"dry_run":  true,
			},
			wantRisk:     "READ",
			wantWouldRun: true,
		},
		{
			name: "jmsx_collect: a check with a modifying command rehearses as MODIFY",
			tool: "jmsx_collect",
			args: map[string]any{
				"asset": "10.0.0.1",
				"checks": []map[string]any{
					{"name": "load", "command": "uptime"},
					{"name": "mode", "command": "git push -u origin main"},
				},
				"dry_run": true,
			},
			wantRisk:     "MODIFY",
			wantWouldRun: true,
		},
		{
			name: "jmsx_collect: a destructive check still outranks the modifying one",
			tool: "jmsx_collect",
			args: map[string]any{
				"asset": "10.0.0.1",
				"checks": []map[string]any{
					{"name": "mode", "command": "chmod 644 /etc/app.conf"},
					{"name": "wipe", "command": "rm -rf /var/lib/x"},
				},
				"dry_run": true,
			},
			wantRisk:     "DANGEROUS",
			wantWouldRun: false,
			wantBlocked:  true,
		},
		{
			name: "jmsx_collect: a read-only check list stays READ",
			tool: "jmsx_collect",
			args: map[string]any{
				"asset":   "10.0.0.1",
				"checks":  []map[string]any{{"name": "disk", "command": "df -h /"}},
				"dry_run": true,
			},
			wantRisk:     "READ",
			wantWouldRun: true,
		},
	}
	for _, tc := range cases {
		out := testsupport.CallToolJSON(t, cs, tc.tool, tc.args)
		if out["dry_run"] != true {
			t.Errorf("%s: dry_run = %v, want true", tc.name, out["dry_run"])
		}
		if out["risk"] != tc.wantRisk {
			t.Errorf("%s: risk = %v, want %s", tc.name, out["risk"], tc.wantRisk)
		}
		if out["would_execute"] != tc.wantWouldRun {
			t.Errorf("%s: would_execute = %v, want %v", tc.name, out["would_execute"], tc.wantWouldRun)
		}
		if blocked, _ := out["blocked"].(string); (blocked != "") != tc.wantBlocked {
			t.Errorf("%s: blocked = %q, want blocked=%v", tc.name, blocked, tc.wantBlocked)
		}
	}
}
