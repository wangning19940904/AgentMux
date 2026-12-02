package workspace

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseProjectFile(t *testing.T) {
	file, err := ParseProjectFile([]byte(`{"setup": ["npm ci", " cp .env.example .env "], "teardown": "docker compose down", "timeout": "90s"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(file.Setup, []string{"npm ci", "cp .env.example .env"}) || !reflect.DeepEqual(file.Teardown, []string{"docker compose down"}) {
		t.Fatalf("file = %+v", file)
	}
	if file.Timeout != 90*time.Second {
		t.Fatalf("timeout = %s", file.Timeout)
	}
	if file, err := ParseProjectFile([]byte(`{}`)); err != nil || file.Timeout != DefaultProjectCommandTimeout || len(file.Setup) != 0 {
		t.Fatalf("empty file = %+v, %v", file, err)
	}
}

func TestParseProjectFileRejectsMistakes(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"setup": "make", "scripts": []}`, `unknown key "scripts"`},
		{`{"$schema": "x"}`, `unknown key "$schema"`},
		{`{"setup": 3}`, "must be a command or a list"},
		{`{"setup": [""]}`, "is empty"},
		{`{"setup": "make | tee log"}`, "shell character"},
		{`{"setup": "FOO=1 make"}`, "sets a variable"},
		{`{"setup": "echo 'open"}`, "not closed"},
		{`{"timeout": "2h"}`, "from 1s to"},
		{`{"timeout": 5}`, "must be a duration"},
		{`[]`, "not a JSON object"},
		{`{"setup": "a"} {}`, "more than one JSON value"},
		{`{"setup": ["1","2","3","4","5","6","7","8","9","10","11"]}`, "at most 10"},
	} {
		if _, err := ParseProjectFile([]byte(tc.body)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.body, err, tc.want)
		}
	}
}

func TestSplitCommand(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"npm ci", []string{"npm", "ci"}},
		{"  go   build  ./...  ", []string{"go", "build", "./..."}},
		{`sh -c 'echo $HOME | tr a b'`, []string{"sh", "-c", "echo $HOME | tr a b"}},
		{`echo "a \"b\" \\ c" 'd'e`, []string{"echo", `a "b" \ c`, "de"}},
		{`echo a\ b ''`, []string{"echo", "a b", ""}},
		{"git log HEAD~1 --format=%H", []string{"git", "log", "HEAD~1", "--format=%H"}},
		{"env FOO=1 make", []string{"env", "FOO=1", "make"}},
		{"./scripts/setup.sh", []string{"./scripts/setup.sh"}},
	} {
		got, err := SplitCommand(tc.in)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SplitCommand(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{"a && b", "a; b", "a > out", "echo $HOME", "echo `id`", "ls *.go", "cd ~", "# comment", "a\nb", "", "x\\"} {
		if got, err := SplitCommand(in); err == nil {
			t.Errorf("SplitCommand(%q) = %q, want an error", in, got)
		}
	}
}
