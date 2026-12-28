package handler

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yi-nology/jumpserver-kit/model/jms"
	"github.com/yi-nology/jumpserver-kit/pkg/jmsapi"
	"github.com/yi-nology/jumpserver-kit/pkg/reg"
	"github.com/yi-nology/jumpserver-kit/pkg/render"
)

// The inventory tool: what the bastion holds, read over the REST API.
// It is how an agent finds the exact asset name before it opens a session.
//
// The rows are the SHARED asset row — the same one the management plane's
// jms_assets_list hands out. Both tools read the same bastion records and
// answer the same question, so they have to answer it in the same words: an
// agent that asked one server must not have to learn a second spelling.
func RegisterInventoryTools(r *reg.Registry, c *jmsapi.Client) {
	type invArgs struct {
		Platform     string `json:"platform,omitempty" jsonschema:"filter by platform, e.g. Linux, Gateway, Kubernetes"`
		Connectivity string `json:"connectivity,omitempty" jsonschema:"only assets whose last connectivity check has this state: ok, err, or - (never checked)"`
		Search       string `json:"search,omitempty" jsonschema:"substring match on name or address"`
	}
	reg.Add(r, &mcp.Tool{
		Name: "jmsx_inventory",
		Description: "List assets known to JumpServer with address, platform and connectivity. Use this to discover " +
			"the exact asset name before calling jmsx_exec. It is the execution plane's view of the same assets " +
			"the management plane's jms_assets_list lists. Filter with platform / connectivity / search: " +
			"connectivity=ok keeps the assets the bastion last reached, which is the useful shortlist before a " +
			"sweep (the state is only as fresh as the last check — jmsx_reachable tests one for real).",
		OutputSchema: render.Schema[render.ListOf[jms.AssetSummary]]()}, func(ctx context.Context, _ *mcp.CallToolRequest, args invArgs) (*mcp.CallToolResult, any, error) {
		// Walk every page instead of asking for one page_size=500: a clamped
		// MAX_PAGE_SIZE or a fleet larger than one page used to be silently
		// truncated. The server's own count comes back too, so the answer can
		// say when the walk saw only a window of the collection.
		rows, serverTotal, err := c.ListCounted(ctx, jmsapi.ResAssets, nil)
		if err != nil {
			return render.Failf("%v", err)
		}
		// filter → map → sort after: the envelope's three counting fields come
		// from render.ListSpec, so this list answers "how many matched" the
		// SAME way the management plane's jms_assets_list does — the two tools
		// are one list seen from two sides.
		decoded := rows
		out := render.ListSpec[map[string]any, jms.AssetSummary]{
			Rows: decoded,
			Keep: func(a map[string]any) bool {
				if args.Platform != "" &&
					!strings.EqualFold(fmt.Sprint(jmsapi.Nested(a, "platform", "name")), args.Platform) {
					return false
				}
				// Connectivity is a labelled field: its VALUE is the state
				// (ok / err / -), and Label reads that value — Display would
				// read the human wording, which is a different thing.
				if args.Connectivity != "" &&
					!strings.EqualFold(jmsapi.Label(a, "connectivity"), args.Connectivity) {
					return false
				}
				if args.Search != "" {
					s := strings.ToLower(args.Search)
					name := strings.ToLower(fmt.Sprint(a["name"]))
					addr := strings.ToLower(fmt.Sprint(a["address"]))
					if !strings.Contains(name, s) && !strings.Contains(addr, s) {
						return false
					}
				}
				return true
			},
			Map: func(a map[string]any) jms.AssetSummary { return jmsapi.AssetSummary(a) },
			Less: func(x, y jms.AssetSummary) bool {
				return x.GetAddress() < y.GetAddress()
			},
			// No limit argument: the local pipeline does not cap, so Max<=0 —
			// truncation comes from the server/walk below.
		}.Build()
		if serverTotal > len(decoded) {
			out.Truncated = true
			out.Note = fmt.Sprintf("the bastion reports %d asset(s) but only %d could be read, "+
				"so this list is a window of the collection, not all of it", serverTotal, len(decoded))
		}
		return render.Text(out)
	})
}
