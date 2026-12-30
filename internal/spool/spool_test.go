package spool

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")

	// Empty file
	events, err := Read(path)
	if err != nil {
		t.Fatalf("Read empty: %v", err)
	}
	if events != nil {
		t.Errorf("Read empty file: got %d events, want nil", len(events))
	}

	// Valid JSONL
	content := `{"t":"pre","ts":1,"sid":"s1","seq":1,"cmd":"hi","cwd":"/x","tty":"pts/0","host":"h"}
{"t":"post","ts":2,"sid":"s1","seq":1,"exit":0,"dur_ms":100,"pipe":[]}
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	events, err = Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(events) != 2 {
		t.Errorf("got %d events, want 2", len(events))
	}
	if events[0].T != "pre" || events[0].Cmd != "hi" {
		t.Errorf("first event = %+v", events[0])
	}
	if events[1].T != "post" || events[1].Exit != 0 {
		t.Errorf("second event = %+v", events[1])
	}
}

func TestReadSkipsInvalid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	content := `{"t":"pre","ts":1,"sid":"s1","seq":1,"cmd":"ok"}
invalid json
{"t":"post","ts":2,"sid":"s1","seq":1,"exit":0,"dur_ms":0,"pipe":[]}
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	events, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(events) != 2 {
		t.Errorf("skipped invalid: got %d events, want 2", len(events))
	}
}

func TestReadFromIncrementalAndPartial(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	line1 := `{"t":"pre","ts":1,"sid":"s1","seq":1,"cmd":"hi","cwd":"/x","tty":"pts/0","host":"h"}`
	line2 := `{"t":"post","ts":2,"sid":"s1","seq":1,"exit":0,"dur_ms":1,"pipe":[]}`
	line3 := `{"t":"pre","ts":3,"sid":"s1","seq":2,"cmd":"pwd","cwd":"/x","tty":"pts/0","host":"h"}`
	initial := line1 + "\n" + line2 + "\n" + line3[:8]
	if err := os.WriteFile(path, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}
	res, err := ReadFrom(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 {
		t.Fatalf("first read: got %d events, want 2", len(res.Events))
	}
	wantOffset := int64(len(line1) + 1 + len(line2) + 1)
	if res.NextOffset != wantOffset {
		t.Errorf("NextOffset = %d, want %d (partial line left unread)", res.NextOffset, wantOffset)
	}
	if res.Truncated {
		t.Error("Truncated should be false")
	}
	if err := os.WriteFile(path, []byte(initial+line3[8:]+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	res2, err := ReadFrom(path, res.NextOffset)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Events) != 1 || res2.Events[0].Cmd != "pwd" {
		t.Fatalf("second read: got %+v, want one pwd pre event", res2.Events)
	}
	res3, err := ReadFrom(path, res2.NextOffset)
	if err != nil {
		t.Fatal(err)
	}
	if len(res3.Events) != 0 {
		t.Errorf("idle read: got %d events, want 0", len(res3.Events))
	}
}

func TestReadFromTruncatedResets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	long := `{"t":"pre","ts":1,"sid":"s1","seq":1,"cmd":"one","cwd":"/x","tty":"pts/0","host":"h"}
{"t":"post","ts":2,"sid":"s1","seq":1,"exit":0,"dur_ms":1,"pipe":[]}
`
	if err := os.WriteFile(path, []byte(long), 0644); err != nil {
		t.Fatal(err)
	}
	short := `{"t":"pre","ts":3,"sid":"s2","seq":1,"cmd":"two","cwd":"/x","tty":"pts/0","host":"h"}
`
	if err := os.WriteFile(path, []byte(short), 0644); err != nil {
		t.Fatal(err)
	}
	res, err := ReadFrom(path, int64(len(long)))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Error("Truncated should be true after file shrink")
	}
	if len(res.Events) != 1 || res.Events[0].Cmd != "two" {
		t.Errorf("got %+v, want one event from restarted read", res.Events)
	}
	if res.NextOffset != int64(len(short)) {
		t.Errorf("NextOffset = %d, want %d", res.NextOffset, len(short))
	}
	resMissing, err := ReadFrom(filepath.Join(dir, "missing.jsonl"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if !resMissing.Truncated || resMissing.NextOffset != 0 || len(resMissing.Events) != 0 {
		t.Errorf("missing file: got %+v, want truncated reset", resMissing)
	}
}

func TestEventsPath(t *testing.T) {
	got := EventsPath("/var/spool/hx")
	want := "/var/spool/hx/events.jsonl"
	if got != want {
		t.Errorf("EventsPath = %q, want %q", got, want)
	}
}
