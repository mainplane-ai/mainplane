package api

import "github.com/mainplane-ai/mainplane/pkg/worker"

// A harness about to restart for an update says so first, so a client that
// then loses it can say why. While the notice holds it rides every answer in
// UpdatingHeader, as JSON, and every worker gets it in a frame. Every answer
// names the release that gave it in VersionHeader. A client keeps the last
// notice while the harness is away. The first answer after clears it, and is
// a failed update when it still comes from From.
const (
	UpdatingHeader = "Mainplane-Updating"
	VersionHeader  = "Mainplane-Version"
)

// Updating is the notice. Workers get it too, so its owner is theirs.
type Updating = worker.Notice
