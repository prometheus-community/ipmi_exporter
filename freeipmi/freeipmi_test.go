// Copyright 2026 The Prometheus Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package freeipmi

import (
	"context"
	"log/slog"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var testLogger = slog.New(slog.DiscardHandler)

// TestExecuteContextKillsHungCommand is the process-pileup regression test:
// a tool that outlives its deadline must be killed, together with any
// grandchildren in its process group, instead of blocking Wait forever
// (https://github.com/prometheus-community/ipmi_exporter/issues/95).
func TestExecuteContextKillsHungCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	start := time.Now()
	// The backgrounded sleep inherits the output pipe; group-SIGTERM must
	// take down both processes.
	result := ExecuteContext(ctx, "/bin/sh", []string{"-c", "sleep 60 & exec sleep 60"}, "", "", testLogger)
	elapsed := time.Since(start)

	if result.err == nil {
		t.Fatalf("expected an error for a killed command, got none (output: %q)", result.output)
	}
	if !strings.Contains(result.err.Error(), "timed out") {
		t.Errorf("expected a timed-out error, got: %v", result.err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("command not killed at deadline: took %s", elapsed)
	}
}

// TestExecuteContextWaitDelayUnblocksOnHeldPipe covers the other hang: the
// child exits cleanly but a grandchild keeps the inherited stdout pipe open.
// WaitDelay must unblock Wait instead of waiting for the grandchild.
func TestExecuteContextWaitDelayUnblocksOnHeldPipe(t *testing.T) {
	oldDelay := waitDelay
	waitDelay = 300 * time.Millisecond
	defer func() { waitDelay = oldDelay }()

	start := time.Now()
	result := ExecuteContext(context.Background(), "/bin/sh", []string{"-c", "sleep 60 & exit 0"}, "", "", testLogger)
	elapsed := time.Since(start)

	// The child exited 0 but Wait was cut short while pipes were held: Go
	// reports exec.ErrWaitDelay, surfaced via the generic error path.
	if result.err == nil {
		t.Fatal("expected an error when output pipes are held past WaitDelay, got none")
	}
	if elapsed > 3*time.Second {
		t.Errorf("Wait not unblocked by WaitDelay: took %s", elapsed)
	}
}

// TestExecuteContextConfigArrivesOnStdin proves the config reaches the child
// via stdin, appended as --config-file /dev/fd/0.
func TestExecuteContextConfigArrivesOnStdin(t *testing.T) {
	config := "driver-type LAN\nprivilege-level admin\n"
	// argv after append: -c <script> sh --config-file /dev/fd/0
	// so $1 = --config-file, $2 = /dev/fd/0
	result := ExecuteContext(context.Background(), "/bin/sh", []string{"-c", `echo "$1 $2"; cat "$2"`, "sh"}, config, "", testLogger)

	if result.err != nil {
		t.Fatalf("unexpected error: %v (output: %q)", result.err, result.output)
	}
	if want := "--config-file /dev/fd/0\n" + config; string(result.output) != want {
		t.Errorf("config did not arrive via /dev/fd/0: got %q, want %q", result.output, want)
	}
}

// TestExecuteContextEmptyConfigStillPassed: an empty config must still be
// handed to the tool. The empty override deliberately masks any system-wide
// /etc/freeipmi/freeipmi.conf; dropping --config-file would unmask it and
// silently change behavior for local default modules.
func TestExecuteContextEmptyConfigStillPassed(t *testing.T) {
	result := ExecuteContext(context.Background(), "/bin/sh", []string{"-c", `echo "$1 $2"; cat "$2"`, "sh"}, "", "", testLogger)

	if result.err != nil {
		t.Fatalf("unexpected error: %v (output: %q)", result.err, result.output)
	}
	if got, want := string(result.output), "--config-file /dev/fd/0\n"; got != want {
		t.Errorf("expected --config-file with an empty config: got %q, want %q", got, want)
	}
}

// TestExecuteContextConfigSurvivesClosedFds closes every fd above stderr
// before reading the config, as sudo does before it runs a command
// (https://github.com/prometheus-community/ipmi_exporter/issues/406).
func TestExecuteContextConfigSurvivesClosedFds(t *testing.T) {
	script := `exec 3<&- 4<&- 5<&- 6<&- 7<&- 8<&- 9<&-; exec cat "$2"`
	for name, config := range map[string]string{
		"empty":                   "",
		"small":                   "driver-type LAN\nsession-timeout 5000\n",
		"larger than pipe buffer": strings.Repeat("# padding\n", 100000),
	} {
		t.Run(name, func(t *testing.T) {
			result := ExecuteContext(context.Background(), "/bin/sh", []string{"-c", script, "sh"}, config, "", testLogger)

			if result.err != nil {
				t.Fatalf("unexpected error: %v (output: %.200q)", result.err, result.output)
			}
			if string(result.output) != config {
				t.Errorf("config was not read completely: got %d bytes, want %d", len(result.output), len(config))
			}
		})
	}
}

// TestExecuteContextUnreadConfig: a config that is never read must neither
// block ExecuteContext nor leak the goroutine writing it.
func TestExecuteContextUnreadConfig(t *testing.T) {
	config := strings.Repeat("# padding\n", 100000)
	for name, tc := range map[string]struct {
		cmd     string
		script  string
		timeout time.Duration
		wantErr string
	}{
		"tool exits early":            {cmd: "/bin/sh", script: "exit 0"},
		"tool killed at deadline":     {cmd: "/bin/sh", script: "exec sleep 60", timeout: 300 * time.Millisecond, wantErr: "timed out"},
		"tool cannot be started":      {cmd: "/nonexistent", wantErr: "no such file"},
		"descendant keeps stdin open": {cmd: "/bin/sh", script: "exec 3<&0; sleep 10 >/dev/null 2>&1 & exit 0"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.timeout)
				defer cancel()
			}

			before := runtime.NumGoroutine()
			start := time.Now()
			result := ExecuteContext(ctx, tc.cmd, []string{"-c", tc.script, "sh"}, config, "", testLogger)
			elapsed := time.Since(start)

			if tc.wantErr == "" && result.err != nil {
				t.Errorf("unexpected error: %v (output: %q)", result.err, result.output)
			}
			if tc.wantErr != "" && (result.err == nil || !strings.Contains(result.err.Error(), tc.wantErr)) {
				t.Errorf("expected an error containing %q, got: %v", tc.wantErr, result.err)
			}
			if elapsed > 3*time.Second {
				t.Errorf("blocked on the unread config: took %s", elapsed)
			}

			// Goroutines owned by os/exec may need a moment to exit.
			for deadline := time.Now().Add(time.Second); runtime.NumGoroutine() > before && time.Now().Before(deadline); {
				time.Sleep(10 * time.Millisecond)
			}
			if after := runtime.NumGoroutine(); after > before {
				t.Errorf("leaked goroutines: %d before, %d after", before, after)
			}
		})
	}
}

// TestExecuteNoTimeoutRegression: the compatibility wrapper without a
// deadline must behave as before.
func TestExecuteNoTimeoutRegression(t *testing.T) {
	result := Execute("/bin/sh", []string{"-c", "echo hello"}, "", "", testLogger)

	if result.err != nil {
		t.Fatalf("unexpected error: %v", result.err)
	}
	if got := strings.TrimSpace(string(result.output)); got != "hello" {
		t.Errorf("expected output hello, got %q", got)
	}
}

// TestExecuteContextTargetAppended keeps the remote-target contract: -h
// must come after --config-file, matching the previous implementation.
func TestExecuteContextTargetAppended(t *testing.T) {
	result := ExecuteContext(context.Background(), "/bin/sh", []string{"-c", `echo "$3" "$4"`, "sh"}, "", "10.0.0.1", testLogger)

	if result.err != nil {
		t.Fatalf("unexpected error: %v", result.err)
	}
	if got := strings.TrimSpace(string(result.output)); got != "-h 10.0.0.1" {
		t.Errorf("expected trailing '-h 10.0.0.1', got %q", got)
	}
}

func TestGetSensorDataReplacesInvalidUTF8(t *testing.T) {
	// BMCs can report sensor names in a single-byte encoding. The values end
	// up as label values, which must be valid UTF-8.
	out := Result{output: []byte("1,Temp \xb0C,Temperature,Nominal,42.00,C,'OK'\n" +
		"2,Fan \xe9,Fan,Nominal,5000.00,RPM,'OK'\n")}

	data, err := GetSensorData(out, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(data) != 2 {
		t.Fatalf("expected 2 sensors, got %d", len(data))
	}
	for _, d := range data {
		if !utf8.ValidString(d.Name) {
			t.Errorf("sensor %d name %q is not valid UTF-8", d.ID, d.Name)
		}
	}
	if want := "Temp �C"; data[0].Name != want {
		t.Errorf("expected name %q, got %q", want, data[0].Name)
	}
}

func TestGetSELEventsReplacesInvalidUTF8(t *testing.T) {
	out := Result{output: []byte("3,Jan-01-2024,10:00:00,Sensor #1,Memory,Warn\xe9ing,Correctable memory error\n")}

	events, err := GetSELEvents(out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if !utf8.ValidString(events[0].State) {
		t.Errorf("event state %q is not valid UTF-8", events[0].State)
	}
}

func TestGetValueReplacesInvalidUTF8(t *testing.T) {
	out := Result{output: []byte("Timer Use: SMS/OS \xe9\n")}

	use, err := GetBMCWatchdogTimerUse(out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !utf8.ValidString(use) {
		t.Errorf("timer use %q is not valid UTF-8", use)
	}
}
