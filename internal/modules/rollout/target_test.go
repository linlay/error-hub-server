package rollout

import (
	"fmt"
	"testing"
)

func TestTargeting(t *testing.T) {
	for _, pair := range [][2]string{{"0.9.9", "0.10.0"}, {"2.0.0-beta.2", "2.0.0-beta.11"}, {"1.0.0-rc.1", "1.0.0"}, {"1.0.0", "1.0.1-alpha.1"}} {
		a, b := pair[0], pair[1]
		if compare(a, b) >= 0 || compare(b, a) <= 0 || compare(a, a) != 0 {
			t.Error(pair)
		}
	}
	c := Context{Mode: "desktop_bundled", OS: "darwin", Version: "0.6.0", Channel: "beta", Arch: "arm64"}
	r := Rule{Percent: 100, OS: "darwin", Mode: "desktop_bundled", Min: "0.6.0", Max: "0.6.1", Channel: "beta", Subjects: []string{"tester"}}
	d := Draft{Flags: []Flag{{Key: "panel", Enabled: true, Rules: []Rule{r, {Percent: 0}}}}, Channels: []Channel{{Channel: "beta", Version: "0.6.1", Rules: []Rule{r}, Artifacts: []Artifact{{OS: "darwin", Arch: "arm64"}}}}}
	eval := func(subject string, c Context) Result { return d.Evaluate("desktop", "device", subject, c) }
	if v := eval("tester", c); !v.Flags["panel"] || v.Release == nil {
		t.Fatal(v)
	}
	for _, subject := range []string{"", "unknown"} {
		if v := eval(subject, c); len(v.Flags) != 2 || v.Flags["updates"] || v.Flags["panel"] || v.Release != nil {
			t.Error(subject, v)
		}
	}
	for _, change := range []func(*Context){
		func(c *Context) { c.Channel = "stable" }, func(c *Context) { c.OS = "linux" }, func(c *Context) { c.Mode = "browser" }, func(c *Context) { c.Version = "0.5.9" }, func(c *Context) { c.Version = "0.6.2" },
	} {
		other := c
		change(&other)
		if v := eval("tester", other); v.Flags["panel"] || v.Release != nil {
			t.Error(other, v)
		}
	}
	other := c
	other.Arch = "x64"
	if _, restricted := eval("tester", other).Flags["updates"]; restricted {
		t.Fatal("unrelated platform restricted")
	}
	d.Flags = append(d.Flags, Flag{Key: "updates"})
	if v := eval("tester", c); v.Release != nil || v.Flags["updates"] {
		t.Fatal(v)
	}
	d.Flags = d.Flags[:1]
	if v := eval("tester", other); !v.Flags["panel"] || v.Release != nil {
		t.Error(v)
	}
	other = c
	other.Version = "0.6.1"
	if v := eval("tester", other); !v.Flags["panel"] || v.Release != nil {
		t.Error(v)
	}
	d.Flags[0].Rules[1].Percent = 100
	if !eval("unknown", c).Flags["panel"] {
		t.Fatal("OR rule ignored")
	}
}

func TestStableExpansion(t *testing.T) {
	d := Draft{Flags: []Flag{{Key: "panel", Enabled: true, Rules: []Rule{{}}}}}
	hits := 0
	for i := range 1000 {
		selected := func(percent int) bool {
			d.Flags[0].Rules[0].Percent = percent
			return d.Evaluate("desktop", fmt.Sprint(i), "", Context{}).Flags["panel"]
		}
		in := selected(20)
		if in {
			hits++
		}
		if in != selected(20) || in && !selected(55) || selected(0) || !selected(100) {
			t.Fatal(i)
		}
	}
	if hits < 150 || hits > 250 {
		t.Fatal(hits)
	}
}
