package doctor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yi-nology/jumpserver-kit/pkg/jmsapi"
)

func TestFirstLinuxAssetHonorsTheCallersContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(2 * time.Second):
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, "{\"count\":1,\"results\":[{\"id\":\"id-a\",\"name\":\"a-ok\",\"address\":\"10.0.0.1\",\"platform\":{\"name\":\"Linux\"}}]}")
	}))
	t.Cleanup(srv.Close)
	c := jmsapi.New(jmsapi.Options{BaseURL: srv.URL, Token: "t", HTTPClient: srv.Client()})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	got := firstLinuxAsset(ctx, c)
	if got != "" {
		t.Fatalf("firstLinuxAsset = %q, want empty while the request timed out", got)
	}
	if elapsed := time.Since(started); elapsed > 700*time.Millisecond {
		t.Fatalf("firstLinuxAsset took %s, want it to stop when the caller's context expired", elapsed)
	}
}
