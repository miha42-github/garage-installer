package screens

import (
	"errors"
	"strings"
	"testing"
)

func TestTruncateErr_ShortErrorUnchanged(t *testing.T) {
	err := errors.New("connection refused")
	if got := TruncateErr(err, 70); got != "connection refused" {
		t.Errorf("TruncateErr() = %q, want unchanged short error", got)
	}
}

func TestTruncateErr_LongErrorTruncatedToSingleLine(t *testing.T) {
	// Modeled on the real error this session's live degrade test produced
	// (see docs/plans/PHASE_1_GARAGE_INSTALLER.md's M5): a multi-clause SSH error
	// wrapping the remote command's Docker stderr.
	err := errors.New(`GetClusterStatus: running "docker exec garage /garage json-api GetClusterStatus" on legacy-node-2.lan: Process exited with status 1 (stderr: Error response from daemon: container 1e7e93f16a62 is not running)`)

	got := TruncateErr(err, 70)

	if strings.Contains(got, "\n") {
		t.Errorf("TruncateErr() contains a newline, want a single line: %q", got)
	}
	if len(got) > 70 {
		t.Errorf("len(TruncateErr()) = %d, want <= 70", len(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("TruncateErr() = %q, want it to end with an ellipsis marker", got)
	}
}

func TestTruncateErr_CollapsesEmbeddedNewlines(t *testing.T) {
	err := errors.New("line one\nline two\n\nline three")
	got := TruncateErr(err, 100)
	if strings.Contains(got, "\n") {
		t.Errorf("TruncateErr() = %q, want embedded newlines collapsed", got)
	}
}
