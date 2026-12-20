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

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prometheus/common/promslog"
)

func TestReloadConfigInvalidSELEventRegex(t *testing.T) {
	logger = promslog.NewNopLogger()

	configFile := filepath.Join(t.TempDir(), "ipmi.yml")
	writeConfig := func(regex string) {
		t.Helper()
		config := "modules:\n  default:\n    collectors:\n    - sel-events\n    sel_events:\n    - name: test\n      regex: '" + regex + "'\n"
		if err := os.WriteFile(configFile, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sc := &SafeConfig{C: &Config{}}
	writeConfig("^Temperature")
	if err := sc.ReloadConfig(configFile); err != nil {
		t.Fatalf("unexpected error loading a valid config: %v", err)
	}

	writeConfig("(")
	if err := sc.ReloadConfig(configFile); err == nil {
		t.Fatal("expected an error for an invalid sel_events regex")
	}

	// The previous config must be kept.
	events := sc.C.Modules["default"].SELEvents
	if len(events) != 1 || events[0].Regex == nil || events[0].Regex.String() != "^Temperature" {
		t.Fatalf("previous config was not kept: %+v", events)
	}
}
