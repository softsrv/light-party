package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

const bootstrapChildEnv = "LIGHT_PARTY_LOGGING_TEST_CHILD"

func TestLoggingBootstrapChild(t *testing.T) {
	if os.Getenv(bootstrapChildEnv) != "1" {
		return
	}
	main()
	t.Fatal("main returned instead of exiting")
}

func TestBootstrapLogStreams(t *testing.T) {
	t.Parallel()

	const poolError = "DB_MIN_CONNS must not exceed DB_MAX_CONNS"
	const configError = "required environment variable APP_BASE_URL is not set"
	const textTime = `time=\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`
	type logRecord struct{ level, message string }
	tests := []struct {
		name        string
		appEnv      string
		earlyExit   bool
		jsonRecords []logRecord
		textRecords []string // full line patterns, excluding the newline
	}{
		{
			name:        "production",
			appEnv:      "production",
			jsonRecords: []logRecord{{"INFO", "starting"}, {"ERROR", poolError}},
		},
		{
			name:   "development",
			appEnv: "development",
			textRecords: []string{
				textTime + ` level=INFO msg=starting env=development port=8080`,
				textTime + ` level=ERROR msg="` + poolError + `" min=2 max=1`,
			},
		},
		{
			name:        "missing base URL before logger setup",
			appEnv:      "production",
			earlyExit:   true,
			textRecords: []string{`\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} ERROR ` + configError},
		},
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestLoggingBootstrapChild$")
			cmd.WaitDelay = time.Second
			// Do not inherit config or test flags from the parent. The pool limits
			// force an exit before any attempt to connect to a database.
			cmd.Env = []string{
				bootstrapChildEnv + "=1",
				"APP_ENV=" + tt.appEnv,
				"DATABASE_URL=unused",
				"JWT_SECRET=" + strings.Repeat("x", 32),
				"SMTP_HOST=example.invalid",
				"SMTP_PORT=25",
				"SMTP_FROM_EMAIL=app@example.invalid",
				"DB_MIN_CONNS=2",
				"DB_MAX_CONNS=1",
			}
			if !tt.earlyExit {
				cmd.Env = append(cmd.Env, "APP_BASE_URL=https://example.invalid")
			}

			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if ctx.Err() != nil || !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				t.Fatalf("bootstrap: want exit status 1, got %v (context: %v)\nstdout: %q\nstderr: %q", err, ctx.Err(), stdout.String(), stderr.String())
			}

			logs, other, stream, otherStream := &stdout, &stderr, "stdout", "stderr"
			if tt.earlyExit {
				logs, other, stream, otherStream = &stderr, &stdout, "stderr", "stdout"
			}
			if other.Len() != 0 {
				t.Errorf("expected empty %s, got %q", otherStream, other.String())
			}
			body, ok := strings.CutSuffix(logs.String(), "\n")
			lines := strings.Split(body, "\n")
			if want := len(tt.jsonRecords) + len(tt.textRecords); !ok || len(lines) != want {
				t.Fatalf("want %d newline-terminated records on %s, got %q", want, stream, logs.String())
			}
			for i, want := range tt.jsonRecords {
				var record struct {
					Time  time.Time `json:"time"`
					Level string    `json:"level"`
					Msg   string    `json:"msg"`
				}
				if err := json.Unmarshal([]byte(lines[i]), &record); err != nil || record.Time.IsZero() || record.Level != want.level || record.Msg != want.message {
					t.Errorf("%s record %d: want JSON %s %q, got %q (decode: %v)", stream, i+1, want.level, want.message, lines[i], err)
				}
			}
			for i, pattern := range tt.textRecords {
				if !regexp.MustCompile(`^` + pattern + `$`).MatchString(lines[i]) {
					t.Errorf("%s record %d: want text matching %q, got %q", stream, i+1, pattern, lines[i])
				}
			}
		})
	}
}
