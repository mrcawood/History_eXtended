package spool

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

// Event is a pre or post event (discriminated by T field).
type Event struct {
	T     string  `json:"t"`
	Ts    float64 `json:"ts"`
	Sid   string  `json:"sid"`
	Seq   int     `json:"seq"`
	Cmd   string  `json:"cmd"`
	Cwd   string  `json:"cwd"`
	Tty   string  `json:"tty"`
	Host  string  `json:"host"`
	Exit  int     `json:"exit"`
	DurMs int64   `json:"dur_ms"`
	Pipe  []int   `json:"pipe"`
}

// ReadResult is one incremental read of the spool file.
type ReadResult struct {
	Events     []Event
	NextOffset int64
	Truncated  bool
}

// ReadFrom reads complete events starting at offset and returns the offset to
// resume from. It never rewrites the spool. A trailing partial line is left
// for the next call. If the file shrank below offset (rotated or cleared), it
// restarts at zero and sets Truncated.
func ReadFrom(eventsPath string, offset int64) (ReadResult, error) {
	f, err := os.Open(eventsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ReadResult{NextOffset: 0, Truncated: offset > 0}, nil
		}
		return ReadResult{}, err
	}
	defer func() {
		_ = f.Close()
	}()
	fi, err := f.Stat()
	if err != nil {
		return ReadResult{}, err
	}
	start := offset
	truncated := false
	if start < 0 || fi.Size() < start {
		start = 0
		truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ReadResult{}, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ReadResult{}, err
	}
	lastNL := bytes.LastIndexByte(data, '\n')
	next := start
	var complete []byte
	if lastNL >= 0 {
		complete = data[:lastNL+1]
		next = start + int64(len(complete))
	}
	var out []Event
	for _, line := range bytes.Split(complete, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
			continue // skip invalid lines
		}
		if e.T != "pre" && e.T != "post" {
			continue
		}
		out = append(out, e)
	}
	return ReadResult{Events: out, NextOffset: next, Truncated: truncated}, nil
}

// Read opens events.jsonl and yields all parsed events. Skips invalid lines.
func Read(eventsPath string) ([]Event, error) {
	res, err := ReadFrom(eventsPath, 0)
	if err != nil {
		return nil, err
	}
	return res.Events, nil
}

// EventsPath returns path to events.jsonl in spool dir.
func EventsPath(spoolDir string) string {
	return filepath.Join(spoolDir, "events.jsonl")
}
