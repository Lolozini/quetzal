package models

import "time"

// InstallLog is the output of the last install a server went through, or tried
// to. Kubernetes keeps it with the pod: stopping the server, or a new pod,
// took away the answer to "why did the install fail". One row per server.
//
// An install script runs with the server's environment, secret variables
// included, and may print them: the log is encrypted at rest and shown to those
// who hold the console only, as the live one is.
type InstallLog struct {
	ID       uint `gorm:"primaryKey" json:"-"`
	ServerID uint `gorm:"uniqueIndex" json:"-"`
	// RunID is the runtime ID of the container that ran the install: it tells
	// one attempt from the next.
	RunID      string    `gorm:"size:190" json:"-"`
	Generation int       `json:"generation"`
	Pod        string    `json:"pod"`
	EndedAt    time.Time `json:"endedAt"`
	State      string    `json:"state"` // "completed", or "failed: Error (exit code 7)"
	Message    string    `gorm:"type:text" json:"message,omitempty"`
	LogEnc     string    `gorm:"type:text" json:"-"`
	Log        string    `gorm:"-" json:"log"`
}
