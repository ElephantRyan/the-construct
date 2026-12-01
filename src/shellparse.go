package main

import "strings"

// tokenizeShell splits a POSIX command into segments of words (§12.4).
// Unquoted ; & | and newlines end a segment; redirections become ">" / ">>" words followed by their target;
// heredoc bodies and here-strings are skipped as data.
func tokenizeShell(cmd string) [][]string {
	var segs [][]string
	var words []string
	var cur strings.Builder
	inWord := false
	var heredocs []heredoc
	skipNextWord := false

	flushWord := func() {
		if inWord {
			if skipNextWord {
				skipNextWord = false
			} else {
				words = append(words, cur.String())
			}
		}
		cur.Reset()
		inWord = false
	}
	endSeg := func() {
		flushWord()
		if len(words) > 0 {
			segs = append(segs, words)
		}
		words = nil
	}

	rs := []rune(cmd)
	n := len(rs)
	for i := 0; i < n; i++ {
		c := rs[i]
		switch {
		case c == '\\':
			if i+1 < n && rs[i+1] == '\n' {
				i++
				continue
			}
			if i+1 < n {
				cur.WriteRune(rs[i+1])
				inWord = true
				i++
			}
		case c == '\'':
			inWord = true
			j := i + 1
			for j < n && rs[j] != '\'' {
				cur.WriteRune(rs[j])
				j++
			}
			i = j
		case c == '"':
			inWord = true
			j := i + 1
			for j < n && rs[j] != '"' {
				if rs[j] == '\\' && j+1 < n && strings.ContainsRune("\"\\$`\n", rs[j+1]) {
					j++
				}
				cur.WriteRune(rs[j])
				j++
			}
			i = j
		case c == '\n':
			endSeg()
			if len(heredocs) > 0 {
				i = skipHeredocs(rs, i+1, heredocs) - 1
				heredocs = nil
			}
		case c == ';' || c == '|':
			endSeg()
		case c == '&':
			if i+1 < n && rs[i+1] == '>' {
				flushWord()
				i++
				op := ">"
				if i+1 < n && rs[i+1] == '>' {
					op = ">>"
					i++
				}
				words = append(words, op)
				continue
			}
			endSeg()
		case c == '>':
			// an fd number directly before > is dropped (2> file)
			if inWord && isDigits(cur.String()) {
				cur.Reset()
				inWord = false
			} else {
				flushWord()
			}
			op := ">"
			if i+1 < n && rs[i+1] == '>' {
				op = ">>"
				i++
			} else if i+1 < n && rs[i+1] == '|' {
				i++
			} else if i+1 < n && rs[i+1] == '&' {
				// >&2 is a dup, not a file
				i++
				for i+1 < n && (rs[i+1] >= '0' && rs[i+1] <= '9' || rs[i+1] == '-') {
					i++
				}
				continue
			}
			words = append(words, op)
		case c == '<':
			flushWord()
			if strings.HasPrefix(string(rs[i:]), "<<<") {
				i += 2
				skipNextWord = true
				continue
			}
			if i+1 < n && rs[i+1] == '<' {
				i++
				strip := false
				if i+1 < n && rs[i+1] == '-' {
					strip = true
					i++
				}
				for i+1 < n && (rs[i+1] == ' ' || rs[i+1] == '\t') {
					i++
				}
				j := i + 1
				var delim strings.Builder
				for j < n && !strings.ContainsRune(" \t\n;&|<>", rs[j]) {
					if rs[j] != '\'' && rs[j] != '"' && rs[j] != '\\' {
						delim.WriteRune(rs[j])
					}
					j++
				}
				heredocs = append(heredocs, heredoc{delim: delim.String(), strip: strip})
				i = j - 1
				continue
			}
			skipNextWord = true
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
		default:
			cur.WriteRune(c)
			inWord = true
		}
	}
	endSeg()
	return segs
}

type heredoc struct {
	delim string
	strip bool
}

// skipHeredocs returns the index just past the last heredoc terminator line.
func skipHeredocs(rs []rune, start int, hs []heredoc) int {
	i := start
	for _, h := range hs {
		for i < len(rs) {
			end := i
			for end < len(rs) && rs[end] != '\n' {
				end++
			}
			line := strings.TrimSuffix(string(rs[i:end]), "\r")
			if h.strip {
				line = strings.TrimLeft(line, "\t")
			}
			i = end + 1
			if line == h.delim {
				break
			}
		}
	}
	if i > len(rs) {
		i = len(rs)
	}
	return i
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
