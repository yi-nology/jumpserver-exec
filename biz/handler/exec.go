package handler

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yi-nology/jumpserver-exec/biz/model/jmsexec"
	"github.com/yi-nology/jumpserver-exec/internal/config"
	"github.com/yi-nology/jumpserver-exec/internal/repository/koko"
	"github.com/yi-nology/jumpserver-kit/pkg/reg"
	"github.com/yi-nology/jumpserver-kit/pkg/render"

	"github.com/yi-nology/jumpserver-kit/model/jms"
	"github.com/yi-nology/jumpserver-kit/pkg/risk"
)

// commandWarnings collects every warning that applies to ONE command result.
//
// The answer has one warning field and three different things can be wrong at
// the same time (the token path fell back, the output was truncated, the exit
// code is unavailable). Assigning each one to the same field let the last one
// silently erase the others (#64); the caller gets all of them, joined.
func commandWarnings(fallbackReason string, truncated bool, code int) []string {
	var warnings []string
	if fallbackReason != "" {
		// The fast path being unavailable is the operator's to fix, and
		// silently paying the slow price hides it.
		warnings = append(warnings, fmt.Sprintf(
			"the connection-token backend was unavailable, so this session went through the koko "+
				"terminal instead, which costs about ten seconds more to open: %s", fallbackReason))
	}
	if truncated {
		warnings = append(warnings, "output was longer than the terminal window, so the top "+
			"is missing. Narrow the result (pipe through head/tail/grep) or re-run "+
			"with full=true, before drawing conclusions from it.")
	}
	if code < 0 {
		warnings = append(warnings, "exit code unavailable (-1): the command most likely "+
			"terminated the shell (bare `exit`) or produced output the terminal "+
			"parser could not recover. Wrap it in a subshell, e.g. `sh -c '...'`.")
	}
	return warnings
}

// The command tools: run a command on a managed machine through the
// bastion, and check whether the bastion can open a shell on it at all.
func RegisterExecTools(r *reg.Registry, cfg config.Config, mem approvalMemory) {
	// ⚠️ The approval memory relaxes ONLY the confirmation gate, never the
	// read-only mode. Since kit #38 the read-only refusal belongs to the
	// registry gate and runs BEFORE any handler — a registered write tool
	// never reaches this body under JMS_READ_ONLY=1. The nil below is
	// therefore defense in depth: it keeps the memory inert even if a
	// future wiring regression lets a call through, so a live remembered
	// approval can never be the thing that lets a dangerous command run
	// in read-only mode. (Before kit #38 the gate's whitelist
	// short-circuited the read-only intercept — measured 2026-11-17 —
	// and this nil was the only line standing between the memory and an
	// executed command.)
	if cfg.ReadOnly {
		mem = nil
	}
	type execArgs struct {
		Asset   string `json:"asset" jsonschema:"asset name, address or partial name as shown in JumpServer, e.g. node-071 or 192.0.2.71"`
		Account string `json:"account,omitempty" jsonschema:"account to log in as on the asset: username or display name (the connection-token path also accepts the UUID). Omit to let the bastion choose: it prefers an active, non-privileged account, and the newer koko UI refuses to pick when the asset has several accounts -- pass this to choose one"`
		Command string `json:"command" jsonschema:"shell command to run on the asset; it runs as the asset account named in the answer (pass account= to choose that account) and is not elevated by the tool -- prefix with sudo -n if the account needs elevation"`
		Timeout int    `json:"timeout,omitempty" jsonschema:"seconds to wait (default 60, max 600)"`
		Full    bool   `json:"full,omitempty" jsonschema:"fetch the COMPLETE output even when it exceeds the terminal window (slower: costs extra round trips)"`
		DryRun  bool   `json:"dry_run,omitempty" jsonschema:"classify the command and report whether it would run, WITHOUT running it (no session, no side effect)"`
		Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true when the command is classified DANGEROUS (rm -rf, reboot, mkfs, privilege changes). A harmless command does not need it"`
	}

	reg.Add(r, &mcp.Tool{
		Name:         "jmsx_exec",
		Description:  "Run a shell command on a JumpServer-managed machine THROUGH THE BASTION (koko 2222), returning stdout+stderr and the exit code. Use it for one command on one machine; jmsx_run runs several commands in one session, jmsx_exec_multi runs one command on many machines. The session is recorded in JumpServer's audit trail. The command runs as the asset account named in the answer -- pass account= to choose it; the tool itself does not elevate, so prefix with 'sudo -n' if the account needs elevation. Output is normally complete; with the koko terminal backend it is bounded by the terminal window, and full=true then fetches the rest (costs extra round trips).",
		OutputSchema: render.Schema[jmsexec.CommandResult]()}, func(ctx context.Context, _ *mcp.CallToolRequest, args execArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.Asset) == "" || strings.TrimSpace(args.Command) == "" {
			return render.Failf("both asset and command are required")
		}
		if err := checkNoControlChars("asset", args.Asset); err != nil {
			return render.Failf("%v", err)
		}
		if err := checkAccountArg(args.Account); err != nil {
			return render.Failf("%v", err)
		}
		// The command is classified before anything else happens, so a
		// destructive one is refused WITHOUT opening a session.
		//
		// The answer is a plan that was not carried out, not an error: the
		// caller reads it, adds confirm=true and goes on. This is the same
		// rule the management plane's jms_job_run applies.
		cmdClass := risk.Classify(args.Command)
		if args.DryRun {
			return render.Text(dryRunCommand(mem, args.Asset, args.Account, args.Command, cmdClass, args.Confirm))
		}
		// The gate reads the SAME judgement the rehearsal above would report —
		// `would` is false exactly when the command needs a confirmation and
		// none was given. The approval memory is consulted here too: a
		// confirm=true granted earlier satisfies the gate for the identical
		// command on the identical asset, and the note it returns rides into
		// the answer so the trail shows why a dangerous command ran.
		riskClass, would, blocked, note := rehearsalM(mem, args.Asset, args.Account, args.Command, cmdClass, args.Confirm, false)
		if !would {
			return render.Text(blockedCommand(args.Asset, args.Command, riskClass, blocked))
		}
		// The 600s ceiling (and the overflow it used to miss) lives in
		// commandTimeout now (#27): this used to clamp `timeout > 600s`
		// AFTER the multiplication, which a wrapped-negative sailed past.
		timeout := commandTimeout(args.Timeout, 60)

		k, err := koko.Open(ctx, cfg.Koko, args.Asset, args.Account, timeout+90*time.Second)
		if err != nil {
			return fail(err)
		}
		defer k.Close()

		out, code, truncated, err := k.Exec(args.Command, timeout)
		if err != nil {
			// ⚠️ The typed error, not its text. The error may know how far
			// the command got — not sent, or MAY ALREADY BE RUNNING on the
			// machine — and that is the one fact the caller cannot work
			// out for itself after a failure, and the one that decides
			// whether running it again is allowed.
			//
			// The agent reads the error's OWN text: the registry turns
			// the error back into an error result unchanged.
			//
			// ⚠️ Two texts DID change in this commit, on purpose: the
			// timeout's and the lost-reply's now say "it may already be
			// running on the machine", because an agent that does not
			// hear it retries — and retrying a command that may still be
			// running is how `rm -rf` runs twice. Every other path is
			// byte for byte what it was.
			return fail(err)
		}
		// The shape of the answer is the contract (idl/jmsexec.thrift),
		// not a map assembled here: the tool produces the contract, so the
		// wire format has one owner.
		res := &jmsexec.CommandResult{
			Asset:    args.Asset,
			Command:  args.Command,
			ExitCode: int32(code),
			Output:   out,
			Via:      k.Describe(),
		}
		// Why the gate let a dangerous command through: either it was
		// confirmed live (and remembered) or it matched a remembered
		// approval. The trail reads this.
		if note != "" {
			res.Note = jms.Opt(note)
		}
		// Which account the command ran as. An asset can carry several, and
		// the session picks one, so the answer says which.
		if acct := k.Account(); acct != "" {
			res.Account = jms.Opt(acct)
		}
		// Whether the session came from the connection pool. It is the
		// difference between a session that paid for a token and a
		// handshake and one that did not.
		res.Reused = jms.OptBool(k.Reused())
		// -1 means the trailing marker never came back, i.e. the command killed
		// the session (a bare `exit`), or its output was not parsable. Say so
		// rather than letting the caller read -1 as a real status.
		if truncated {
			if args.Full {
				full, ferr := k.PullCommandOutput(args.Command, timeout)
				if ferr != nil {
					res.FullOutputError = jms.Opt(ferr.Error())
				} else {
					res.Output = full
					res.OutputBytes = jms.OptInt32(int32(len(full)))
					truncated = false
					res.Via = "jumpserver koko (bastion), recorded; full output re-read in chunks"
				}
			}
			if truncated {
				res.Truncated = jms.OptBool(true)
			}
		}
		// One warning field, several things may be wrong at once: keep them
		// all rather than letting the last one overwrite the earlier ones.
		if warnings := commandWarnings(k.FallbackReason(), truncated, code); len(warnings) > 0 {
			res.Warning = jms.Opt(strings.Join(warnings, "; "))
		}
		return render.Text(res)
	})

	type pingArgs struct {
		Asset   string `json:"asset" jsonschema:"asset name or address to test"`
		Account string `json:"account,omitempty" jsonschema:"account to log in as on the asset: username or display name (the connection-token path also accepts the UUID). Omit to let the bastion choose: it prefers an active, non-privileged account, and the newer koko UI refuses to pick when the asset has several accounts -- pass this to choose one"`
	}
	reg.Add(r, &mcp.Tool{
		Name:         "jmsx_reachable",
		Description:  "Check whether the bastion can open a shell on an asset (auth, permission and protocol all have to work). Use before a long job. Kubernetes assets have no shell: they answer reachable=false with the jump-host kubectl guidance, not a green light.",
		OutputSchema: render.Schema[jmsexec.ReachableResult]()}, func(ctx context.Context, _ *mcp.CallToolRequest, args pingArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.Asset) == "" {
			return render.Failf("asset is required")
		}
		if err := checkAssetArg(args.Asset); err != nil {
			return render.Failf("%v", err)
		}
		if err := checkAccountArg(args.Account); err != nil {
			return render.Failf("%v", err)
		}
		res := &jmsexec.ReachableResult{Asset: args.Asset}
		k, err := koko.Open(ctx, cfg.Koko, args.Asset, args.Account, 90*time.Second)
		if err != nil {
			res.Error, res.Delivery = errFields(err)
			return render.Text(res)
		}
		defer k.Close()

		out, code, truncated, err := k.Exec("id -un; hostname", 30*time.Second)
		_ = truncated
		if err != nil {
			res.Error, res.Delivery = errFields(err)
			return render.Text(res)
		}
		// An empty result with no exit code means the shell opened but the probe
		// produced nothing parsable (a router that accepts the connection but
		// never runs the command, or output the parser could not recover).
		// Reporting that as reachable would be a false positive.
		if code < 0 && strings.TrimSpace(out) == "" {
			res.Error = jms.Opt("opened a shell but the probe returned no parsable output " +
				"(exit code unavailable); the asset may not complete a session")
			return render.Text(res)
		}
		res.Reachable = true
		res.WhoamiHostname = jms.Opt(out)
		res.ExitCode = jms.OptInt32(int32(code))
		return render.Text(res)
	})
}
