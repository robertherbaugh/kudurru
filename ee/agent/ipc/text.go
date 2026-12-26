package ipc

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// escapes are the sequences that control a terminal: CSI, the string sequences up to
// their end (OSC sets titles and links), and the short ones.
var escapes = regexp.MustCompile("(?s)(?:\x1b\\[|\u009b)[0-?]*[ -/]*[@-~]?|(?:\x1b[]PX^_]|[\u009d\u0090\u0098\u009e\u009f]).*?(?:\x07|\x1b\\\\|\u009c|$)|\x1b[ -/]*[0-~]?")

// PlainText makes text of a server, a network or another program safe to show (11.10,
// rule 9): without terminal sequences, control characters, direction marks and other
// invisible characters, and at most limit characters long. With lines, line breaks
// stay; else each run of white space becomes one space.
//
// The service cleans every text before it sends it, and the command line cleans it
// again before it prints it.
func PlainText(s string, limit int, lines bool) string {
	s = strings.ToValidUTF8(s, "\ufffd")
	s = escapes.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' && lines:
			return r
		case r == '\t' || r == '\n' || r == '\r' || unicode.In(r, unicode.Z):
			return ' '
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs):
			return -1
		}
		return r
	}, s)
	if !lines {
		s = strings.Join(strings.Fields(s), " ")
	}
	s = strings.TrimSpace(s)
	n := 0
	for i := range s {
		if n == limit {
			return strings.TrimSpace(s[:i])
		}
		n++
	}
	return s
}

// Records says in one sentence what the server keeps about this computer, for the status
// icon and the command line. It is empty when the server has not said.
func Records(l deviceproto.Logging) string {
	s := ""
	switch l.Mode {
	case deviceproto.LogOff, deviceproto.LogNothing:
		return "The server keeps no record of what this computer looks up."
	case deviceproto.LogFull:
		s = "The server records the names that this computer looks up"
	case deviceproto.LogAnonymizeClient:
		s = "The server records the names that are looked up, with a pseudonym for this computer"
	case deviceproto.LogHideDomains:
		s = "The server records when this computer looks something up, without the names"
	case deviceproto.LogHideDomainsClients:
		return "The server records that something is looked up, without the names and without this computer."
	default:
		return ""
	}
	if l.Address {
		s += ", and the network address it asks from"
	}
	return s + "."
}
