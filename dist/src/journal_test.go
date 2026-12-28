package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestJournalLevels(t *testing.T) {
	const errors = "<3>failure\n"
	const warnings = errors + "<4>warning\n"
	const startup = warnings + "<6>lanhibp starting version=" + version + " log_level="
	for _, tc := range []struct{ name, want string }{
		{"none", ""}, {"error", errors}, {"warn", warnings}, {"info", startup + "info\n"}, {"debug", startup + "debug\n<7>checkpoint\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c config
			if err := json.Unmarshal([]byte(`{"log_level":"`+tc.name+`"}`), &c); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			j := newJournal(&out, c.LogLevel, true)
			old := journal
			journal = j
			t.Cleanup(func() { journal = old })
			var m mirror
			m.status.Store(&progress{})
			public, err := json.Marshal(m.snapshot())
			if err != nil || bytes.Contains(public, []byte(`"log_level"`)) {
				t.Fatal(string(public), err)
			}
			report := m.localSnapshot()
			data, err := json.Marshal(report)
			if err != nil || !bytes.Contains(data, []byte(`"log_level":"`+tc.name+`"`)) {
				t.Fatal(string(data), err)
			}
			var cli bytes.Buffer
			if err := report.print(&cli); err != nil || !strings.Contains(cli.String(), "Log level:     "+tc.name+"\n") {
				t.Fatal(cli.String(), err)
			}
			j.err.Print("failure")
			j.warn.Print("warning")
			j.startup()
			j.debug.Print("checkpoint")
			if out.String() != tc.want {
				t.Fatalf("got %q, want %q", out.String(), tc.want)
			}
		})
	}
}
func TestInvalidJournalLevel(t *testing.T) {
	for _, raw := range []string{`""`, `"verbose"`, `"WARN"`, "null", "2", "true"} {
		var c config
		if json.Unmarshal([]byte(`{"log_level":`+raw+`}`), &c) == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
