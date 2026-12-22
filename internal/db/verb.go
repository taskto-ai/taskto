package db

import "strings"

type verb uint8

const (
	reads  verb = 0
	writes verb = 1
	begins verb = 2
)

func verbOf(query string) verb {
	s := sqlScanner{rest: query}
	found := reads
	for {
		word := s.word()
		if word == "" {
			return found
		}
		if word == ";" {
			continue
		}
		found |= verbAfter(word, s)
		if !strings.Contains(s.rest, ";") {
			return found
		}
		s.until(";")
	}
}

func verbAfter(word string, s sqlScanner) verb {
	switch word {
	case "SELECT", "VALUES", "EXPLAIN", "PRAGMA", "ATTACH", "DETACH", "COMMIT", "END", "ROLLBACK", "RELEASE":
		return reads
	case "BEGIN", "SAVEPOINT":
		return begins
	case "VACUUM":
		if s.until("INTO", ";") == "INTO" {
			return reads
		}
	case "WITH":
		switch s.until("SELECT", "VALUES", "INSERT", "UPDATE", "DELETE", "REPLACE", ";") {
		case "SELECT", "VALUES":
			return reads
		}
	}
	return writes
}

type sqlScanner struct {
	rest  string
	depth int
}

func (s *sqlScanner) until(stops ...string) string {
	for {
		word := s.word()
		if word == "" {
			return ""
		}
		for _, stop := range stops {
			if word == stop {
				return word
			}
		}
	}
}

func (s *sqlScanner) word() string {
	for s.rest != "" {
		switch b := s.rest[0]; {
		case strings.HasPrefix(s.rest, "--"):
			s.skipPast("\n", 2)
		case strings.HasPrefix(s.rest, "/*"):
			s.skipPast("*/", 2)
		case b == '\'' || b == '"' || b == '`':
			s.skipPast(string(b), 1)
		case b == '[':
			s.skipPast("]", 1)
		case b == '(':
			s.depth++
			s.rest = s.rest[1:]
		case b == ')':
			s.depth--
			s.rest = s.rest[1:]
		case b == ';':
			s.depth, s.rest = 0, s.rest[1:]
			return ";"
		case inWord(b):
			end := 1
			for end < len(s.rest) && inWord(s.rest[end]) {
				end++
			}
			word := s.rest[:end]
			s.rest = s.rest[end:]
			if s.depth == 0 {
				return strings.ToUpper(word)
			}
		default:
			s.rest = s.rest[1:]
		}
	}
	return ""
}

func (s *sqlScanner) skipPast(end string, from int) {
	at := strings.Index(s.rest[from:], end)
	if at < 0 {
		s.rest = ""
		return
	}
	s.rest = s.rest[from+at+len(end):]
}

func inWord(b byte) bool {
	return b == '_' || b == '$' || b >= 0x80 || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
