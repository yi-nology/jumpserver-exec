package handler

// The inventory filter set: platform, connectivity, search.
//
// Connectivity is the one an agent reaches for before a sweep — "which of
// these has the bastion actually reached" — and it is a labelled field in
// the bastion's answer, so the filter has to read its VALUE (ok / err / -),
// not its display word.

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/jumpserver-exec/internal/service/policy"
	"github.com/yi-nology/jumpserver-kit/pkg/jmsapi"
	"github.com/yi-nology/jumpserver-kit/pkg/reg"
	"github.com/yi-nology/jumpserver-kit/pkg/testsupport"
)

// inventoryBastion serves three assets, one per connectivity state.
func inventoryBastion(t *testing.T) *jmsapi.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"count":3,"results":[`+
			`{"id":"id-a","name":"a-ok","address":"10.0.0.1","connectivity":"ok","platform":{"name":"Linux"}},`+
			`{"id":"id-b","name":"b-err","address":"10.0.0.2","connectivity":"err","platform":{"name":"Linux"}},`+
			`{"id":"id-c","name":"c-never","address":"10.0.0.3","connectivity":"-","platform":{"name":"Gateway"}}]}`)
	}))
	t.Cleanup(srv.Close)
	return jmsapi.New(jmsapi.Options{BaseURL: srv.URL, Token: "t", HTTPClient: srv.Client()})
}

func TestInventoryFiltersByConnectivity(t *testing.T) {
	c := inventoryBastion(t)
	cs := testsupport.NewSession(t, "inventory", reg.Options{Policy: policy.Table},
		func(r *reg.Registry) { RegisterInventoryTools(r, c) })

	// Case-insensitive, like the platform filter.
	out := testsupport.CallToolJSON(t, cs, "jmsx_inventory", map[string]any{"connectivity": "OK"})
	if total, _ := out["total"].(float64); total != 1 {
		t.Fatalf("total = %v, want 1 (only a-ok is ok)", out["total"])
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v, want one row", items)
	}
	row, _ := items[0].(map[string]any)
	if name, _ := row["name"].(string); name != "a-ok" {
		t.Errorf("the surviving row is %q, want a-ok", name)
	}

	// No filter keeps every machine — the state is an observation, not a
	// reason to hide the rest of the estate.
	out = testsupport.CallToolJSON(t, cs, "jmsx_inventory", map[string]any{})
	if total, _ := out["total"].(float64); total != 3 {
		t.Errorf("total = %v, want 3 with no filter", out["total"])
	}

	// The never-checked state is spelled "-", and it is a filter value.
	out = testsupport.CallToolJSON(t, cs, "jmsx_inventory", map[string]any{"connectivity": "-"})
	if total, _ := out["total"].(float64); total != 1 {
		t.Errorf("total = %v, want 1 (c-never)", out["total"])
	}
}
