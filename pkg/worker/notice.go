package worker

import (
	"fmt"
	"time"
)

// An update is a download and a restart: a minute or two. Ten is something
// wrong, and the user should know it.
const UpdatingLong = 10 * time.Minute

// Notice is the harness's notice that it restarts to become release To,
// from From, since Since. The Updating frame carries it to workers, and
// api.UpdatingHeader to connectors.
type Notice struct {
	From  string    `json:"from"`
	To    string    `json:"to"`
	Since time.Time `json:"since"`
}

// Line is the notice as a client shows it at now.
func (u Notice) Line(now time.Time) string {
	d := now.Sub(u.Since)
	ago := "less than a minute ago"
	if m := int(d.Minutes()); m > 0 {
		ago = fmt.Sprintf("%d min ago", m)
	}
	s := fmt.Sprintf("Mainplane is updating to %s, started %s.", u.To, ago)
	if d >= UpdatingLong {
		s += " This is taking longer than expected."
	}
	return s
}

// Failed is what a client says when the harness came back still on From.
func (u Notice) Failed() string {
	return fmt.Sprintf("The update to %s failed. Mainplane is back on %s.", u.To, u.From)
}
