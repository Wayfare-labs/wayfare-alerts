package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wayfare-labs/wayfare/runstore"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// record appends invented runs, one per integrity value, six hours apart.
func record(t *testing.T, dir string, start int, integrity ...string) {
	t.Helper()
	store, err := runstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range integrity {
		err := store.Append(context.Background(), &runstore.Record{
			Corridor: "TEST-A", Integrity: v, RecordedAt: at(start + i),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func at(n int) time.Time { return t0.Add(time.Duration(n) * 6 * time.Hour) }

func run(t *testing.T, now time.Time, args ...string) (string, error) {
	t.Helper()
	var out, diag bytes.Buffer
	err := cli(args, &out, &diag, now)
	return out.String(), err
}

func alerts(out string) int { return strings.Count(out, "ALERT") }

func TestRunReportsEachChangeOnce(t *testing.T) {
	dir, state := t.TempDir(), filepath.Join(t.TempDir(), "state.json")
	step := func(now int, want int, why string) string {
		t.Helper()
		out, err := run(t, at(now), "run", "-data", dir, "-state", state)
		if err != nil {
			t.Fatal(err)
		}
		if alerts(out) != want {
			t.Fatalf("%s: %d alerts, want %d\n%s", why, alerts(out), want, out)
		}
		return out
	}
	record(t, dir, 0, "DIRECT", "NO-MARKET")
	step(1, 0, "the first look sets the starting point")
	record(t, dir, 2, "DIRECT")
	step(2, 1, "a new change")
	step(2, 0, "nothing new")
	if out := step(5, 1, "silence"); !strings.Contains(out, "O3") {
		t.Errorf("want a silence alert: %s", out)
	}
	step(9, 0, "the same silence")
	record(t, dir, 9, "DIRECT")
	step(9, 0, "runs are back and nothing changed")
	step(12, 1, "a second silence is a new one")
	record(t, dir, 13, "DIRECT")
	step(16, 1, "runs came back and stopped again between two looks")
}

func TestFailedOutputIsRetried(t *testing.T) {
	dir, state := t.TempDir(), filepath.Join(t.TempDir(), "state.json")
	record(t, dir, 0, "DIRECT")
	if _, err := run(t, at(0), "run", "-data", dir, "-state", state); err != nil {
		t.Fatal(err)
	}
	record(t, dir, 1, "NO-MARKET")
	args := []string{"run", "-data", dir, "-state", state}
	if err := cli(args, brokenPipe{}, &bytes.Buffer{}, at(1)); err == nil {
		t.Fatal("lost output was reported as success")
	}
	if out, err := run(t, at(1), args...); err != nil || alerts(out) != 1 {
		t.Errorf("the lost alert was not repeated: %q, %v", out, err)
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestCorrectionDoesNotRepeatAnAlert(t *testing.T) {
	dir, state := t.TempDir(), filepath.Join(t.TempDir(), "state.json")
	record(t, dir, 0, "DIRECT")
	args := []string{"run", "-data", dir, "-state", state}
	if out, err := run(t, at(3), args...); err != nil || alerts(out) != 1 {
		t.Fatalf("want one silence alert, got %q, %v", out, err)
	}
	store, err := runstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), &runstore.Record{
		Corridor: "TEST-A", Integrity: "DIRECT", RecordedAt: at(3),
		Correction: &runstore.Correction{TargetSeq: 1, Reason: "invented"},
	}); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, at(6), args...); err != nil || alerts(out) != 0 {
		t.Errorf("the same silence was reported again: %q, %v", out, err)
	}
}

func TestRotationPastTheMarkIsRefused(t *testing.T) {
	dir, state := t.TempDir(), filepath.Join(t.TempDir(), "state.json")
	args := []string{"run", "-data", dir, "-state", state}
	rotate := func(keep int) {
		t.Helper()
		store, err := runstore.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Rotate(context.Background(), keep); err != nil {
			t.Fatal(err)
		}
	}
	record(t, dir, 0, "DIRECT", "DIRECT")
	if _, err := run(t, at(1), args...); err != nil {
		t.Fatal(err)
	}
	record(t, dir, 2, "NO-MARKET")
	rotate(2) // run 2, the one last looked at, is still there
	if out, err := run(t, at(2), args...); err != nil || alerts(out) != 1 {
		t.Fatalf("rotation that kept the mark: %q, %v", out, err)
	}
	record(t, dir, 3, "DIRECT", "DIRECT", "DIRECT")
	rotate(2) // run 3 is gone, and with it the change from 3 to 4
	before, _ := os.ReadFile(state)
	if _, err := run(t, at(5), args...); err == nil {
		t.Error("skipped runs that were removed before they were looked at")
	}
	if after, _ := os.ReadFile(state); !bytes.Equal(before, after) {
		t.Error("moved the mark past runs nobody looked at")
	}
}

func TestNothingIsPrintedUnlessEveryHistoryIsUsable(t *testing.T) {
	add := func(dir, corridor, integrity string, n int) {
		t.Helper()
		store, err := runstore.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Append(context.Background(), &runstore.Record{
			Corridor: corridor, Integrity: integrity, RecordedAt: at(n),
		}); err != nil {
			t.Fatal(err)
		}
	}
	dir, state := t.TempDir(), filepath.Join(t.TempDir(), "state.json")
	args := []string{"run", "-data", dir, "-state", state}
	add(dir, "TEST-A", "DIRECT", 0)
	add(dir, "TEST-B", "DIRECT", 0)
	if _, err := run(t, at(0), args...); err != nil {
		t.Fatal(err)
	}
	add(dir, "TEST-A", "NO-MARKET", 1) // A has news to report
	last := filepath.Join(dir, "TEST-B"+runstore.FileExt)
	if err := os.Remove(last); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(state)
	refused := func(why string) {
		t.Helper()
		out, err := run(t, at(1), args...)
		if err == nil || !strings.Contains(err.Error(), "TEST-B") {
			t.Errorf("%s: got error %v, want one naming TEST-B", why, err)
		}
		if out != "" {
			t.Errorf("%s: printed before refusing: %q", why, out)
		}
		if now, _ := os.ReadFile(state); !bytes.Equal(before, now) {
			t.Errorf("%s: changed the state file", why)
		}
	}
	refused("a corridor disappeared")
	add(dir, "TEST-B", "DIRECT", 1)
	refused("a corridor was replaced")
}

func TestReplay(t *testing.T) {
	dir := t.TempDir()
	record(t, dir, 0, "DIRECT", "NO-MARKET", "NO-MARKET", "DIRECT")
	out, err := run(t, at(99), "replay", "-data", dir, "-json")
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var got struct {
			Kind  string
			Alert struct {
				Rule  string
				ToSeq int64 `json:"to_seq"`
			}
		}
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		if got.Kind == "alert" && got.Alert.Rule == "C1" {
			seqs = append(seqs, got.Alert.ToSeq)
		}
	}
	if len(seqs) != 2 || seqs[0] != 2 || seqs[1] != 4 {
		t.Errorf("structure alerts at runs %v, want [2 4]", seqs)
	}
}

func TestRefusals(t *testing.T) {
	dir := t.TempDir()
	record(t, dir, 0, "DIRECT", "NO-MARKET")
	file := filepath.Join(dir, "TEST-A"+runstore.FileExt)
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(t.TempDir(), "state.json")
	if _, err := run(t, at(1), "run", "-data", dir, "-state", state); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(t.TempDir(), "typo")
	if _, err := run(t, at(1), "replay", "-data", missing); err == nil {
		t.Error("accepted a directory that does not exist")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("created the directory it was asked to read")
	}
	if _, err := run(t, at(1), "replay", "-data", t.TempDir()); err == nil {
		t.Error("accepted a directory with no history")
	}

	edited := bytes.Replace(good, []byte("NO-MARKET"), []byte("DIRECT"), 1)
	if bytes.Equal(edited, good) {
		t.Fatal("the test edited nothing")
	}
	write(t, file, edited)
	if _, err := run(t, at(1), "replay", "-data", dir); err == nil {
		t.Error("accepted a history that was edited")
	}

	write(t, file, good[:bytes.IndexByte(good, '\n')+1])
	if _, err := run(t, at(1), "run", "-data", dir, "-state", state); err == nil {
		t.Error("accepted a history shorter than what was reported")
	}

	other := t.TempDir()
	record(t, other, 5, "DIRECT", "DIRECT", "DIRECT")
	if _, err := run(t, at(8), "run", "-data", other, "-state", state); err == nil {
		t.Error("accepted a different history")
	}

	write(t, file, good)
	write(t, state, []byte("null"))
	if _, err := run(t, at(1), "run", "-data", dir, "-state", state); err == nil {
		t.Error("accepted a damaged state file")
	}
}

func write(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}
