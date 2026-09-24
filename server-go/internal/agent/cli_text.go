// Argument-text unescaping for the agent CLI (cli-parse.ts:unescapeChat
// parity). Kept in its own file so the parity contract with the Node CLI is
// obvious: an agent writing `cgpool reply <id> 'line1\nline2'` gets real
// newlines on BOTH runtimes, not literal backslash-n on one of them.
package agent

import "strings"

// unescapeChat decodes the backslash escapes an agent writes into an inline
// argv body. The shell never expands `\n` inside quotes, so without this a
// multi-line reply posts the two characters `\` and `n` verbatim — the
// observed bug ("回得消息很多又有 \n").
//
// Only argv-derived text is unescaped. Bodies read from --file / --stdin are
// taken verbatim: those never pass through a shell, so their backslashes are
// the author's real intent.
//
// Byte-wise iteration is safe: 0x5C (backslash) never occurs inside a
// multi-byte UTF-8 sequence, so CJK content passes through untouched.
func unescapeChat(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch s[i+1] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\\':
			b.WriteByte('\\')
		case '\'':
			b.WriteByte('\'')
		case '"':
			b.WriteByte('"')
		default:
			// Unknown escape: keep both bytes so `\d` in a regex or a Windows
			// path survives intact (cli-parse.ts default branch parity).
			b.WriteByte('\\')
			b.WriteByte(s[i+1])
		}
		i++
	}
	return b.String()
}

// splitUnescaped splits a comma-separated argv value and unescapes each part
// (Node poll options parity: `parsed.positional.slice(3).map(unescapeChat)`).
func splitUnescaped(value, sep string) []string {
	parts := strings.Split(value, sep)
	for i := range parts {
		parts[i] = unescapeChat(parts[i])
	}
	return parts
}
