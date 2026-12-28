package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestJournalLevels(t *testing.T) {
	const errors = "<3>failure\n"
	const warnings = errors + "<4>warning\n"
	const info = warnings + "<6>startup\n"
	for _, tc := range []struct{ name, want string }{
		{"none", ""}, {"error", errors}, {"warn", warnings}, {"info", info}, {"debug", info + "<7>checkpoint\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c config
			if err := json.Unmarshal([]byte(`{"log_level":"`+tc.name+`"}`), &c); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			j := newJournal(&out, c.LogLevel, true)
			j.err.Print("failure")
			j.warn.Print("warning")
			j.info.Print("startup")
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
