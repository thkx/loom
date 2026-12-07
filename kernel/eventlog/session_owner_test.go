package eventlog

import "testing"

func TestJobIDFromSessionID(t *testing.T) {
	tests := []struct {
		name      string
		sessionID string
		want      string
	}{
		{name: "root session", sessionID: "job-a", want: "job-a"},
		{name: "DAG child session", sessionID: "job-a:inspect", want: "job-a"},
		{name: "step ID may contain colon", sessionID: "job-a:review:final", want: "job-a"},
		{name: "empty session", sessionID: "", want: ""},
		{name: "empty job prefix", sessionID: ":inspect", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := JobIDFromSessionID(tt.sessionID); got != tt.want {
				t.Fatalf("JobIDFromSessionID(%q) = %q, want %q", tt.sessionID, got, tt.want)
			}
		})
	}
}
