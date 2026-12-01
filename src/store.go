package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

var errNotFound = errors.New("not found")

func constructHome() string {
	if h := os.Getenv("CONSTRUCT_HOME"); h != "" {
		return filepath.Clean(expandTilde(h))
	}
	return filepath.Join(homeDir(), "construct")
}

func expandTilde(p string) string {
	if p == "~" {
		return homeDir()
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(homeDir(), p[2:])
	}
	return p
}

func homePath(parts ...string) string {
	return filepath.Join(append([]string{constructHome()}, parts...)...)
}

func statePath(parts ...string) string {
	return filepath.Join(append([]string{constructHome(), "state"}, parts...)...)
}

var lockDepth int
var lockHandle *os.File

// withLock runs fn holding the global state lock; nested calls reuse the held lock.
func withLock(fn func() error) error {
	if lockDepth > 0 {
		lockDepth++
		defer func() { lockDepth-- }()
		return fn()
	}
	if err := os.MkdirAll(statePath(), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(statePath(".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockFile(f); err != nil {
		return fmt.Errorf("lock state: %w", err)
	}
	lockDepth, lockHandle = 1, f
	defer func() {
		lockDepth, lockHandle = 0, nil
		_ = unlockFile(f)
	}()
	return fn()
}

// atomicWrite writes data to path via a temp file and rename, retrying briefly on sharing violations.
func atomicWrite(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	var err error
	delay := 10 * time.Millisecond
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			_ = os.Remove(tmp)
			return err
		}
		time.Sleep(delay)
		if delay < 200*time.Millisecond {
			delay *= 2
		}
	}
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(path, append(data, '\n'))
}

func readJSONFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func recordPath(kind, id string) string { return statePath(kind, id+".json") }

func readRecord(kind, id string, v any) error { return readJSONFile(recordPath(kind, id), v) }

func writeRecord(kind, id string, v any) error { return writeJSONFile(recordPath(kind, id), v) }

func deleteRecord(kind, id string) error {
	err := os.Remove(recordPath(kind, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// listRecords loads every record of a kind, sorted by the numeric suffix of the id (then by name).
func listRecords[T any](kind string) ([]T, error) {
	entries, err := os.ReadDir(statePath(kind))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			ids = append(ids, strings.TrimSuffix(e.Name(), ".json"))
		}
	}
	sortIDs(ids)
	out := make([]T, 0, len(ids))
	for _, id := range ids {
		var v T
		if err := readRecord(kind, id, &v); err != nil {
			return nil, fmt.Errorf("%s/%s: %w", kind, id, err)
		}
		out = append(out, v)
	}
	return out, nil
}

func idNum(id string) int {
	i := strings.LastIndex(id, "-")
	n, err := strconv.Atoi(id[i+1:])
	if err != nil {
		return -1
	}
	return n
}

func sortIDs(ids []string) {
	sort.SliceStable(ids, func(i, j int) bool {
		a, b := idNum(ids[i]), idNum(ids[j])
		if a != b {
			return a < b
		}
		return ids[i] < ids[j]
	})
}

// nextID increments state/counters/<prefix>; callers must hold the lock.
func nextID(prefix string) (string, error) {
	path := statePath("counters", prefix)
	n := 0
	if data, err := os.ReadFile(path); err == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(string(data)))
	}
	n++
	if err := atomicWrite(path, []byte(strconv.Itoa(n)+"\n")); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%d", prefix, n), nil
}

func nowStamp() string { return time.Now().UTC().Format(time.RFC3339) }

// appendEvent appends one JSON line to state/events.jsonl under the lock.
func appendEvent(event string, fields map[string]any) error {
	return withLock(func() error {
		line, err := eventLine(event, fields)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(statePath("events.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.Write(append(line, '\n'))
		return err
	})
}

func eventLine(event string, fields map[string]any) ([]byte, error) {
	at, _ := json.Marshal(nowStamp())
	ev, _ := json.Marshal(event)
	head := `{"at":` + string(at) + `,"event":` + string(ev)
	if len(fields) == 0 {
		return []byte(head + "}"), nil
	}
	rest, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	// at and event lead, then the fields in key order
	return []byte(head + "," + string(rest[1:])), nil
}

type Event struct {
	At     string         `json:"at"`
	Event  string         `json:"event"`
	Fields map[string]any `json:"-"`
	Raw    string         `json:"-"`
}

func readEvents() ([]Event, error) {
	data, err := os.ReadFile(statePath("events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseEvents(string(data)), nil
}

func parseEvents(data string) []Event {
	var out []Event
	for _, line := range splitLines(data) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		e := Event{Fields: m, Raw: line}
		e.At, _ = m["at"].(string)
		e.Event, _ = m["event"].(string)
		out = append(out, e)
	}
	return out
}
