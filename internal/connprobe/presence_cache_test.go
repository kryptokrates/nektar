package connprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPConnectionsHandlerCachesUnprobedAndInvalidates(t *testing.T) {
	home := t.TempDir()
	checkFalse := false
	h := NewHTTPConnectionsHandler(func(_ *http.Request) Options {
		return Options{
			Home:          home,
			DataDir:       home,
			Network:       "memory",
			CheckHostApps: &checkFalse,
		}
	})

	call := func() int64 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/connections?client=claude", nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			CheckedUnixMs int64 `json:"checkedUnixMs"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out.CheckedUnixMs
	}

	InvalidateCache()
	ts1 := call()
	ts2 := call()
	if ts1 != ts2 {
		t.Fatalf("expected second unprobed /v1/connections call to hit TTL cache (ts1=%d ts2=%d)", ts1, ts2)
	}
	InvalidateCache()
	if len(connCache) != 0 {
		t.Fatalf("expected InvalidateCache to clear connCache, got %d entries", len(connCache))
	}
}
