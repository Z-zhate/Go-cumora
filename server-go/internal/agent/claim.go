// cumora claim / unclaim — protocol negation (cli.ts cmdClaim parity).
// Generic conversation/activity claims are deliberately GONE: reserving
// a slot ("claim count-8") then sleep-waiting was slow and wrong. The
// server's reply HELD gates settle races; the only real claim is a
// board-card deliverable (cumora card claim). unclaim is a no-op.
package agent

// ClaimUnavailableReason is the exact CLI text the agent sees.
const ClaimUnavailableReason = `Claiming a turn / game slot / activity is not a thing anymore. ` +
	`Do NOT reserve a position and wait for it. Read the latest posts and send the REAL next item (` +
	"`cumora reply`" + `); ` +
	`if a peer moved the room while you composed, the reply comes back HELD with the newer messages — re-read and resend. ` +
	`That IS the coordination. The only claim that exists is for a genuine shared DELIVERABLE on the board: ` +
	"`cumora card claim <cardId>`" + `.`

// UnclaimNoopText is the unclaim response.
const UnclaimNoopText = `ok — nothing to release. Cumora no longer uses generic claims; just post, the server settles races.`

// ClaimCLI renders the claim outcome (always the protocol negation).
func ClaimCLI() (string, bool) {
	return ClaimUnavailableReason, false // false = error exit (usage semantics)
}

// UnclaimCLI renders the unclaim outcome (harmless no-op).
func UnclaimCLI() (string, bool) {
	return UnclaimNoopText, true
}
