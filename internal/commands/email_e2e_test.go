package commands

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nicolasacchi/pmx/internal/client"
)

func TestE2EEmailSendGateBlocks(t *testing.T) {
	cr, err := runCmd(t, 200, `{"MessageID":"a"}`,
		"email", "send", "--from", "no-reply@example.com", "--to", "me@example.com",
		"--subject", "smoke", "--text", "hello")
	if err == nil {
		t.Fatal("expected gate error without --yes")
	}
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 6 {
		t.Errorf("want APIError ExitCode 6, got %v", err)
	}
	if cr.Hit {
		t.Error("gate must block before any request")
	}
}

func TestE2EEmailSend(t *testing.T) {
	cr, err := runCmd(t, 200, `{"MessageID":"a"}`,
		"email", "send", "--from", "no-reply@example.com", "--to", "me@example.com",
		"--subject", "smoke", "--text", "hello", "--yes")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if cr.Method != "POST" || cr.Path != "/email" {
		t.Errorf("method/path = %s %s", cr.Method, cr.Path)
	}
	b := string(cr.Body)
	if !strings.Contains(b, `"From":"no-reply@example.com"`) {
		t.Errorf("body missing From: %s", b)
	}
	if !strings.Contains(b, `"To":"me@example.com"`) {
		t.Errorf("body missing To: %s", b)
	}
	if !strings.Contains(b, `"Subject":"smoke"`) {
		t.Errorf("body missing Subject: %s", b)
	}
	if cr.ServerToken != "srv-tok" {
		t.Errorf("server token not sent: %q", cr.ServerToken)
	}
	if cr.AccountToken != "" {
		t.Errorf("account token must not be sent on server scope: %q", cr.AccountToken)
	}
}

func TestE2EEmailSendTemplateGateBlocks(t *testing.T) {
	cr, err := runCmd(t, 200, `{"MessageID":"a"}`,
		"email", "send-template", "--from", "no-reply@example.com", "--to", "me@example.com",
		"--alias", "welcome", "--model-file", tmpJSON(t, `{"name":"A"}`))
	if err == nil {
		t.Fatal("expected gate error without --yes")
	}
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 6 {
		t.Errorf("want APIError ExitCode 6, got %v", err)
	}
	if cr.Hit {
		t.Error("gate must block before any request")
	}
}

func TestE2EEmailSendTemplate(t *testing.T) {
	cr, err := runCmd(t, 200, `{"MessageID":"a"}`,
		"email", "send-template", "--from", "no-reply@example.com", "--to", "me@example.com",
		"--alias", "welcome", "--model-file", tmpJSON(t, `{"name":"A"}`), "--yes")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if cr.Method != "POST" || cr.Path != "/email/withTemplate" {
		t.Errorf("method/path = %s %s", cr.Method, cr.Path)
	}
	b := string(cr.Body)
	if !strings.Contains(b, `"From":"no-reply@example.com"`) {
		t.Errorf("body missing From: %s", b)
	}
	if !strings.Contains(b, `"To":"me@example.com"`) {
		t.Errorf("body missing To: %s", b)
	}
	if !strings.Contains(b, `"TemplateAlias":"welcome"`) {
		t.Errorf("body missing TemplateAlias: %s", b)
	}
	if !strings.Contains(b, `"TemplateModel":{"name":"A"}`) {
		t.Errorf("body missing TemplateModel: %s", b)
	}
	if cr.ServerToken != "srv-tok" {
		t.Errorf("server token not sent: %q", cr.ServerToken)
	}
	if cr.AccountToken != "" {
		t.Errorf("account token must not be sent on server scope: %q", cr.AccountToken)
	}
}

// Postmark requires TemplateModel. An empty one is accepted only when the user
// writes it: it would send an e-mail with blank variables.
func TestE2EEmailSendTemplateModel(t *testing.T) {
	send := []string{"email", "send-template", "--from", "no-reply@example.com", "--to", "me@example.com", "--alias", "welcome", "--yes"}
	for _, args := range [][]string{nil, {"--model-file", tmpJSON(t, `[]`)}, {"--model-file", tmpJSON(t, `null`)}} {
		cr, err := runCmd(t, 200, `{"MessageID":"a"}`, append(send[:len(send):len(send)], args...)...)
		if apiErr := wantExit3(t, err); !strings.Contains(apiErr.Detail, "--model-file") {
			t.Errorf("%v: %+v", args, apiErr)
		}
		if cr.Hit {
			t.Errorf("%v: refused after a request", args)
		}
	}
	cr, err := runCmd(t, 200, `{"MessageID":"a"}`, append(send, "--model-file", tmpJSON(t, `{}`))...)
	if err != nil || !strings.Contains(string(cr.Body), `"TemplateModel":{}`) {
		t.Errorf("err = %v, body = %s", err, cr.Body)
	}
}

func TestE2EEmailSendBatchGateBlocks(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "batch.json")
	if err := os.WriteFile(f, []byte(`[{"From":"no-reply@example.com","To":"me@example.com"}]`), 0o600); err != nil {
		t.Fatalf("write batch file: %v", err)
	}
	cr, err := runCmd(t, 200, `[{"MessageID":"a"}]`, "email", "send-batch", "--file", f)
	if err == nil {
		t.Fatal("expected gate error without --yes")
	}
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 6 {
		t.Errorf("want APIError ExitCode 6, got %v", err)
	}
	if cr.Hit {
		t.Error("gate must block before any request")
	}
}

func TestE2EEmailSendBatch(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "batch.json")
	if err := os.WriteFile(f, []byte(`[{"From":"no-reply@example.com","To":"me@example.com"}]`), 0o600); err != nil {
		t.Fatalf("write batch file: %v", err)
	}
	cr, err := runCmd(t, 200, `[{"MessageID":"a"}]`, "email", "send-batch", "--file", f, "--yes")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if cr.Method != "POST" || cr.Path != "/email/batch" {
		t.Errorf("method/path = %s %s", cr.Method, cr.Path)
	}
	b := string(cr.Body)
	if !strings.Contains(b, `"From":"no-reply@example.com"`) {
		t.Errorf("body missing From: %s", b)
	}
	if !strings.Contains(b, `"To":"me@example.com"`) {
		t.Errorf("body missing To: %s", b)
	}
	if cr.ServerToken != "srv-tok" {
		t.Errorf("server token not sent: %q", cr.ServerToken)
	}
	if cr.AccountToken != "" {
		t.Errorf("account token must not be sent on server scope: %q", cr.AccountToken)
	}
}
