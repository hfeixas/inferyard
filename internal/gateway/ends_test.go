package gateway

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
)

// Whoever has a cloud's model behind a name hears of its last day in time, twice, and again when the day is another.
func TestAModelThatItsCloudWillStop(t *testing.T) {
	t.Parallel()
	dir, clock := t.TempDir(), time.Date(2026, 5, 11, 9, 0, 0, 0, time.UTC)
	day := func(n int) int64 { return time.Date(2026, 5, 11+n, 0, 0, 0, 0, time.UTC).Unix() }
	var g *Gateway
	ends := map[string]int64{"old": day(100), "older": day(20), "unused": day(5), "both": day(5)}
	report := func() {
		s := detect.Server{Port: 8000, Engine: "azure", State: detect.Ready, APIs: []string{"chat"}, Cloud: true}
		for _, id := range []string{"old", "older", "unused", "both", "new"} {
			s.Models = append(s.Models, detect.Model{ID: id, Loaded: true, Kind: "chat", Ends: ends[id]})
		}
		here := detect.Server{Port: 8001, Engine: "vllm", State: detect.Ready, APIs: []string{"chat"}, Models: []detect.Model{{ID: "both", Loaded: true, Kind: "chat"}}}
		g.fleet.report(agent.Report{ID: "mac", Name: "mac", Servers: []detect.Server{s, here}})
	}
	start := func() {
		var err error
		if g, _, err = New(dir, "test", slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
		g.gate.now = func() time.Time { return clock }
		if !g.store.joined("mac") {
			g.store.Join("mac", strings.Repeat("secret", 8))
		}
		g.store.Share(place("mac", 8000), true)
		report()
	}
	start()
	is := func(when, want string) {
		t.Helper()
		var out []string
		for range 3 {
			for _, c := range g.watcher.look(clock, g.signs(Tell{URL: "http://x"})) {
				out = append(out, c.Kind+" "+c.State+": "+c.Text)
			}
			clock = clock.Add(steadyFor)
		}
		if got := strings.Join(out, "\n"); got != want {
			t.Errorf("%s it said\n%s\nand not\n%s", when, got, want)
		}
	}
	shows := func(name, want string) {
		t.Helper()
		var got []string
		all, _ := g.names()
		for _, v := range all {
			for _, e := range v.Ends {
				if v.Name == name {
					got = append(got, e.Model+" "+e.At.Format(time.DateOnly)+map[bool]string{true: " soon"}[e.Soon])
				}
			}
		}
		if s := strings.Join(got, ", "); s != want {
			t.Errorf("%s shows %q, not %q", name, s, want)
		}
	}
	g.store.SetAlias(Alias{Name: "coding", Targets: []string{"new", "old", "both"}})
	g.store.SetAlias(Alias{Name: "review", Targets: []string{"mac/OLD"}})
	is("a hundred days before", "")
	shows("coding", "")
	clock = clock.AddDate(0, 0, 20)
	is("eighty days before", "")
	shows("coding", "old 2026-08-19")
	shows("review", "old 2026-08-19")
	clock = clock.AddDate(0, 0, 51)
	is("a month before", "ending near: old stops on 19 August 2026, by its cloud's own date. coding, review use it.")
	shows("coding", "old 2026-08-19 soon")
	is("a minute later", "")
	start()
	is("after a restart", "")
	clock = clock.AddDate(0, 0, 23)
	is("a week before", "ending full: old stops on 19 August 2026, by its cloud's own date. coding, review use it.")
	is("a minute later", "")

	// Its cloud thinks again, twice.
	ends["old"] = day(300)
	report()
	is("with a later day", "")
	ends["old"] = day(110)
	report()
	is("with an earlier day", "ending near: old stops on 29 August 2026, by its cloud's own date. coding, review use it.")
	ends["old"] = day(150)
	report()
	is("with a day two months away", "")
	clock = clock.AddDate(0, 0, 30)
	is("a month before that", "ending near: old stops on 8 October 2026, by its cloud's own date. coding, review use it.")

	// A model that is put behind a name in its last days is news as well, and one that is taken away no more.
	g.store.SetAlias(Alias{Name: "coding", Targets: []string{"new"}})
	if err := g.store.SetTrial("coding", &Trial{Model: "older", Share: 10}); err != nil {
		t.Fatal(err)
	}
	g.store.SetAlias(Alias{Name: "review", Targets: []string{"new"}})
	is("for one whose day has passed", "ending full: older was to stop on 31 May 2026, by its cloud's own date. coding uses it.")
	g.store.SetTrial("coding", nil)
	g.store.SetAlias(Alias{Name: "coding", Targets: []string{"new", "both"}})
	is("when none is left", "")
	shows("coding", "")
}
