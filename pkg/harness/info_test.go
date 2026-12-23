package harness

import (
	"math"
	"testing"

	"github.com/mainplane-ai/mainplane/pkg/catalog"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// A session costs what its steps cost, each at the rates of its own prompt.
func TestLongPrompts(t *testing.T) {
	base := catalog.Rates{Input: 0.1, Output: 0.5, CacheRead: 0.01, CacheWrite: 0.2}
	mid := catalog.Rates{Input: 0.5, Output: 2.5, CacheRead: 0.05, CacheWrite: 1}
	top := catalog.Rates{Input: 2, Output: 4, CacheRead: 0.2, CacheWrite: 3}
	cost := catalog.Cost{Rates: base, Tiers: []catalog.Tier{{Over: 100_000, Rates: mid}, {Over: 272_000, Rates: top}}}
	chain := []statefile.Record{{Header: statefile.Header{Kind: statefile.Start}}, {Header: statefile.Header{Kind: statefile.Config}, Body: []byte("{}")}}
	want := 0.0
	for _, s := range []struct {
		u statefile.Usage
		r catalog.Rates
	}{
		{statefile.Usage{Input: 1000, Output: 500, CacheWrite: 60_000}, base},
		{statefile.Usage{Input: 10_000, Output: 7, CacheRead: 60_000, CacheWrite: 30_000}, base}, // exactly 100k
		{statefile.Usage{Input: 10_001, Output: 7, CacheRead: 60_000, CacheWrite: 30_000}, mid},
		{statefile.Usage{Input: 180_000, Output: 9, Samples: 2}, base}, // two runs over 90k
		{statefile.Usage{Input: 1, Output: 900, CacheRead: 290_000, CacheWrite: 5000}, top},
		{statefile.Usage{Input: 5, Output: 20, CacheWrite: 40_000}, base}, // a shorter prompt again
	} {
		chain = append(chain, statefile.Record{Header: statefile.Header{Kind: statefile.Step, Usage: &s.u}})
		want += (float64(s.u.Input)*s.r.Input + float64(s.u.Output)*s.r.Output + float64(s.u.CacheRead)*s.r.CacheRead + float64(s.u.CacheWrite)*s.r.CacheWrite) / 1e6
	}
	info, err := infoOf("x", statefile.StatusClosed, chain)
	if err != nil {
		t.Fatal(err)
	}
	if got := cost.Of(info.Usage, info.Long); math.Abs(got-want) > 1e-9 {
		t.Errorf("cost %v, by hand %v", got, want)
	}
}
