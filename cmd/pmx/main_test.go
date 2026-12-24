package main

import (
	"errors"
	"io"
	"os"
	"testing"

	"github.com/nicolasacchi/pmx/internal/client"
	"github.com/nicolasacchi/pmx/internal/commands"
)

func TestReport(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		code       int
		wantStdout bool
	}{
		{"answer already printed", &commands.ReportedError{}, 1, false},
		{"API error", &client.APIError{StatusCode: 404}, 4, true},
		{"other error", errors.New("x"), 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := os.Stdout
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			os.Stdout = w
			code := report(tt.err)
			_ = w.Close()
			os.Stdout = old
			out, _ := io.ReadAll(r)
			if code != tt.code || (len(out) > 0) != tt.wantStdout {
				t.Errorf("code = %d, stdout = %q", code, out)
			}
		})
	}
}
