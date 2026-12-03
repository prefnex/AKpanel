package services

import (
	"strings"
	"testing"
	"time"
)

func testHAConfig() HAFailoverConfig {
	return HAFailoverConfig{
		Group: "gabc123", Name: "EU", Epoch: 0, Data: "primary",
		DBServers: []string{"primary", "n1"}, Members: []string{"primary", "n1"},
		Voters: []string{"primary", "n1", "w1"},
		Servers: map[string]HAServerRef{
			"primary": {Name: "Main", CN: "primary", IP: "10.88.0.1"},
			"n1":      {Name: "Frankfurt 2", CN: "node:n1", IP: "10.88.0.2"},
			"w1":      {Name: "Witness", CN: "node:w1", IP: "10.88.0.3"},
		},
		Host: "akp-data-gabc123", Auto: true, ReplPassword: strings.Repeat("a", 24), SessPassword: strings.Repeat("b", 24),
	}
}

func TestValidHAConfig(t *testing.T) {
	if err := validHAConfig(testHAConfig()); err != nil {
		t.Fatal(err)
	}
	bad := []func(*HAFailoverConfig){
		func(c *HAFailoverConfig) { c.Group = "../x" },
		func(c *HAFailoverConfig) { c.Host = "evil" },
		func(c *HAFailoverConfig) { c.Data = "nobody" },
		func(c *HAFailoverConfig) { c.Servers["n1"] = HAServerRef{CN: "node:n1", IP: "1.2.3.4; }"} },
		func(c *HAFailoverConfig) { c.Servers["n1"] = HAServerRef{CN: "primary", IP: "10.88.0.2"} }, // a node posing as the primary
		func(c *HAFailoverConfig) { c.Voters = append(c.Voters, "ghost") },
		func(c *HAFailoverConfig) { c.ReplPassword = "short" },
		func(c *HAFailoverConfig) { c.SessPassword = strings.Repeat("x", 24) + "\nrequirepass" },
	}
	for i, f := range bad {
		c := testHAConfig()
		f(&c)
		if validHAConfig(c) == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
}

func TestHAMajorityAndLease(t *testing.T) {
	for _, c := range []struct {
		n, voters int
		want      bool
	}{{1, 2, false}, {2, 2, true}, {2, 3, true}, {1, 3, false}, {2, 4, false}, {3, 4, true}, {0, 0, false}} {
		if haMajority(c.n, c.voters) != c.want {
			t.Fatalf("%d of %d", c.n, c.voters)
		}
	}
	now := time.Now()
	if haLeaseHeld(time.Time{}, now) {
		t.Fatal("a server that never saw a majority must stay read-only")
	}
	if !haLeaseHeld(now.Add(-10*time.Second), now) || haLeaseHeld(now.Add(-haFenceAfter-time.Second), now) {
		t.Fatal("lease window")
	}
	// Safety: the old data server stops writing before anyone may take over.
	if !(haFenceAfter < haPromoteAfter && haVoteAfter < haPromoteAfter) {
		t.Fatal("fence must come before promotion")
	}
}

func TestHAShouldGrant(t *testing.T) {
	l := haLocal{Config: testHAConfig()}
	if ok, why := haShouldGrant(l, "w1", "n1", 1, time.Minute); !ok {
		t.Fatalf("witness should vote: %s", why)
	}
	cases := []struct {
		name      string
		mut       func(*haLocal)
		self, can string
		epoch     int64
		down      time.Duration
	}{
		{"data server alive", nil, "primary", "n1", 1, time.Minute},
		{"still answers here", nil, "w1", "n1", 1, 5 * time.Second},
		{"old epoch", func(x *haLocal) { x.Config.Epoch = 3 }, "w1", "n1", 3, time.Minute},
		{"voted for another", func(x *haLocal) { x.VotedEpoch, x.VotedFor = 1, "n2" }, "w1", "n1", 1, time.Minute},
		{"not a replica", nil, "w1", "w1", 1, time.Minute},
		{"manual only", func(x *haLocal) { x.Config.Auto = false }, "w1", "n1", 1, time.Minute},
	}
	for _, c := range cases {
		x := haLocal{Config: testHAConfig()}
		x.Config.Servers = map[string]HAServerRef{}
		for k, v := range l.Config.Servers {
			x.Config.Servers[k] = v
		}
		if c.mut != nil {
			c.mut(&x)
		}
		if ok, _ := haShouldGrant(x, c.self, c.can, c.epoch, c.down); ok {
			t.Fatalf("%s: granted", c.name)
		}
	}
	// The same candidate may ask again in the same epoch.
	l.VotedEpoch, l.VotedFor = 1, "n1"
	if ok, _ := haShouldGrant(l, "w1", "n1", 1, time.Minute); !ok {
		t.Fatal("repeat vote for the same candidate")
	}
}

func TestHAPromoteOrderAndMerge(t *testing.T) {
	c := testHAConfig()
	c.DBServers = []string{"primary", "n1", "w1"}
	if w, ok := haPromoteWait(c, "n1"); !ok || w != haPromoteAfter {
		t.Fatalf("first candidate: %v %v", w, ok)
	}
	if w, ok := haPromoteWait(c, "w1"); !ok || w != haPromoteAfter+haCandidateDelay {
		t.Fatalf("second candidate: %v", w)
	}
	if _, ok := haPromoteWait(c, "primary"); ok {
		t.Fatal("the data server is not a candidate")
	}
	// A configuration from the primary never takes a failover back.
	local := &haLocal{Config: testHAConfig()}
	local.Config.Epoch, local.Config.Data = 2, "n1"
	in := testHAConfig()
	out := mergeHAConfig(local, in)
	if out.Epoch != 2 || out.Data != "n1" {
		t.Fatalf("merge: %d %s", out.Epoch, out.Data)
	}
	in.Epoch, in.Data = 3, "primary"
	if out := mergeHAConfig(local, in); out.Epoch != 3 || out.Data != "primary" {
		t.Fatal("a newer epoch wins")
	}
}

func TestRenderHAHosts(t *testing.T) {
	block := renderHAHosts(map[string]string{"akp-data-gb": "10.88.0.2", "akp-data-ga": "10.88.0.1"})
	want := "# BEGIN AKpanel HA (managed: data address of each high-availability group)\n10.88.0.1 akp-data-ga\n10.88.0.2 akp-data-gb\n# END AKpanel HA\n"
	if block != want {
		t.Fatalf("got %q", block)
	}
	hosts := "127.0.0.1 localhost\n" + block + "::1 ip6-localhost\n"
	if got := haHostsBlockRe.ReplaceAllString(hosts, ""); got != "127.0.0.1 localhost\n::1 ip6-localhost\n" {
		t.Fatalf("strip: %q", got)
	}
}

func TestHAFailoverReason(t *testing.T) {
	g := HAGroup{Members: []string{"primary", "n1"}, DataServer: "primary", Database: HADatabase{Mode: "replica", Members: []string{"primary", "n1"}}}
	if r := haFailoverReason(g); !strings.Contains(r, "witness") {
		t.Fatalf("two servers: %q", r)
	}
	g.Witness = "w1"
	if r := haFailoverReason(g); r != "" {
		t.Fatalf("with a witness: %q", r)
	}
	g.Database.Mode = "single"
	if haFailoverReason(g) == "" {
		t.Fatal("single mode has nothing to fail over to")
	}
}
