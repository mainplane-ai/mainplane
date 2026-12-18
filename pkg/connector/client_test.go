package connector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRecordsText(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query().Get("bodies"))
	}))
	defer srv.Close()
	c := &Client{Local: srv.URL}
	for _, text := range []bool{true, false} {
		if _, err := c.Records(context.Background(), "s", 0, "", text); err != nil {
			t.Fatal(err)
		}
	}
	if got[0] != "text" || got[1] != "" {
		t.Fatalf("bodies = %q, want [text ]", got)
	}
}
