package harness

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/install"
	"github.com/spf13/cobra"
)

type queryOutputWriter struct {
	writeErr error
	flushErr error
	flushes  int
}

func (w *queryOutputWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return len(p), nil
}

func (w *queryOutputWriter) Flush() error {
	w.flushes++
	return w.flushErr
}

func TestPluginQueryOutputErrors(t *testing.T) {
	writeErr := errors.New("cannot write report")
	flushErr := errors.New("cannot flush report")
	for _, query := range []struct {
		name       string
		fixture    func(*testing.T)
		command    func(func() Writer) *cobra.Command
		args       []string
		statusArgs []string
		statusErr  error
		badArgs    []string
		badErr     error
	}{
		{
			name: "info", fixture: infoFixture, command: GetInfoCmd,
			args: []string{"acme/scanner"}, statusArgs: []string{"acme/missing"}, statusErr: install.ErrNotPublished,
			badArgs: []string{"bad"}, badErr: install.ErrInvalidArgument,
		},
		{
			name: "outdated", fixture: func(t *testing.T) { outdatedFixture(t, "1.1.0") }, command: GetOutdatedCmd,
			statusArgs: []string{"--exit-code"}, statusErr: install.ErrUpdatesAvailable,
			badArgs: []string{"acme/missing"}, badErr: install.ErrNotInstalled,
		},
	} {
		t.Run(query.name, func(t *testing.T) {
			query.fixture(t)
			for _, tc := range []struct {
				name     string
				args     []string
				writeErr error
				flushErr error
				want     error
				code     int
			}{
				{"text write fails", query.args, writeErr, nil, writeErr, InternalError},
				{"JSON write fails", append(query.args, "--json"), writeErr, nil, writeErr, InternalError},
				{"flush fails", query.args, nil, flushErr, flushErr, InternalError},
				{"write and flush fail", query.args, writeErr, flushErr, writeErr, InternalError},
				{"preserve query status", query.statusArgs, nil, flushErr, query.statusErr, TestFail},
				{"preserve usage error", query.badArgs, nil, flushErr, query.badErr, BadUsage},
			} {
				t.Run(tc.name, func(t *testing.T) {
					w := &queryOutputWriter{writeErr: tc.writeErr, flushErr: tc.flushErr}
					cmd := query.command(func() Writer { return w })
					cmd.SetOut(io.Discard)
					cmd.SetErr(&bytes.Buffer{})
					cmd.SetArgs(append([]string{}, tc.args...))
					err := cmd.Execute()
					if !errors.Is(err, tc.want) || ExitCode(err) != tc.code {
						t.Errorf("error = %v, exit = %d, want %v, exit %d", err, ExitCode(err), tc.want, tc.code)
					}
					if w.flushes != 1 {
						t.Errorf("flushed %d times, want 1", w.flushes)
					}
				})
			}
		})
	}
}
