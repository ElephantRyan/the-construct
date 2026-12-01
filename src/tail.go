package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func init() {
	register("tail", "tail <lane> [--n 40] [--follow]   any", cmdTail)
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// renderStreamLine turns one stream-json line into zero or more display lines.
func renderStreamLine(line string) []string {
	if strings.TrimSpace(line) == "" {
		return nil
	}
	var m struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		Result  string `json:"result"`
		Message struct {
			Content []struct {
				Type  string         `json:"type"`
				Text  string         `json:"text"`
				Name  string         `json:"name"`
				Input map[string]any `json:"input"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		return []string{"! " + clip(line, 200)}
	}
	switch m.Type {
	case "assistant":
		var out []string
		for _, c := range m.Message.Content {
			switch c.Type {
			case "text":
				if strings.TrimSpace(c.Text) != "" {
					out = append(out, "◆ "+clip(c.Text, 200))
				}
			case "tool_use":
				detail := ""
				for _, k := range []string{"command", "file_path", "pattern", "url", "description"} {
					if v, ok := c.Input[k].(string); ok && v != "" {
						detail = v
						break
					}
				}
				out = append(out, clip("→ "+c.Name+" "+detail, 150))
			}
		}
		return out
	case "result":
		return []string{"■ turn ended: " + clip(firstNonEmpty(m.Subtype, "done")+" "+m.Result, 150)}
	case "system":
		if m.Subtype == "init" {
			return []string{"● session started"}
		}
	}
	return nil
}

// readTailWindow reads the last 64KB, skipping a first line that is likely cut and any incomplete last line.
func readTailWindow(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const window = 64 * 1024
	off := int64(0)
	if st.Size() > window {
		off = st.Size() - window
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	s := string(data)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		s = s[:i]
	} else {
		return nil, nil
	}
	lines := splitLines(s)
	if off > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	return lines, nil
}

func renderedTail(path string, n int) []string {
	lines, err := readTailWindow(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range lines {
		out = append(out, renderStreamLine(l)...)
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// latestActivity is the last rendered line of a lane's log and its age.
func latestActivity(lane string) (string, string) {
	p := logsPath(lane + ".jsonl")
	r := renderedTail(p, 1)
	if len(r) == 0 {
		return "", ""
	}
	st, err := os.Stat(p)
	if err != nil {
		return r[0], ""
	}
	return r[0], humanAge(time.Since(st.ModTime()))
}

func humanAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return strconv.Itoa(int(d.Seconds())) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h"
	}
	return strconv.Itoa(int(d.Hours()/24)) + "d"
}

func cmdTail(a Args) error {
	lane := a.Arg(0)
	if lane == "" {
		return fmt.Errorf("usage: tail <lane> [--n 40] [--follow]")
	}
	n := 40
	if v, err := strconv.Atoi(a.Get("n")); err == nil && v > 0 {
		n = v
	}
	p := logsPath(lane + ".jsonl")
	for _, l := range renderedTail(p, n) {
		fmt.Println(l)
	}
	if !a.Bool("follow") {
		return nil
	}
	off := int64(0)
	if st, err := os.Stat(p); err == nil {
		off = st.Size()
	}
	pending := ""
	for {
		time.Sleep(500 * time.Millisecond)
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if st.Size() < off {
			off, pending = 0, ""
		}
		if st.Size() == off {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		f.Seek(off, io.SeekStart)
		data, _ := io.ReadAll(f)
		f.Close()
		off += int64(len(data))
		pending += string(data)
		for {
			i := strings.Index(pending, "\n")
			if i < 0 {
				break
			}
			for _, l := range renderStreamLine(strings.TrimSuffix(pending[:i], "\r")) {
				fmt.Println(l)
			}
			pending = pending[i+1:]
		}
	}
}
