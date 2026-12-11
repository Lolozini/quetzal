package store

import (
	"encoding/json"
	"strings"

	"github.com/lolozini/quetzal/internal/models"
)

// Until Status.CrashLog, a crash message quoted the last error line of the
// game's log: "...; its log ends with: <line>", or "..., out of memory: <line>
// — give it more memory". A log is console data, which can echo the server's
// secret variables, and the message was shown to everyone who may view the
// server, in its status and in its server.crashed events.
const (
	legacyLogEnds   = "; its log ends with: "
	legacyOOM       = ", out of memory: "
	legacyOOMAdvice = " — give it more memory"
)

// withoutLegacyCrashLog is msg without the log line it quotes, and whether it
// quoted one. A notice joined to a status message after the line goes with it,
// since nothing marks where the line ends.
func withoutLegacyCrashLog(msg string) (string, bool) {
	ends, oom := strings.Index(msg, legacyLogEnds), strings.Index(msg, legacyOOM)
	switch {
	case oom >= 0 && (ends < 0 || oom < ends):
		// The advice follows the line, and is what the message is for.
		if j := strings.LastIndex(msg, legacyOOMAdvice); j > oom {
			return msg[:oom] + ", out of memory" + msg[j:], true
		}
		return msg[:oom] + ", out of memory", true
	case ends >= 0:
		return msg[:ends], true
	}
	return msg, false
}

// scrubLegacyCrashLogs takes the game's log line out of the crash messages an
// earlier controller wrote: the servers' status, which the next reconcile pass
// rewrites anyway, and their server.crashed events, which would have kept it
// until pruned. It runs at every start, so a line an earlier controller still
// running wrote is caught too; a database already clean is two reads.
func (s *Store) scrubLegacyCrashLogs() error {
	likeEnds, likeOOM := "%"+legacyLogEnds+"%", "%"+legacyOOM+"%"

	var events []struct {
		ID  uint
		Val string
	}
	if err := s.db.Model(&models.Event{}).Select("id AS id", "message AS val").
		Where(&models.Event{Type: models.EventServerCrashed}).
		Where("(message LIKE ? OR message LIKE ?)", likeEnds, likeOOM).
		Scan(&events).Error; err != nil {
		return err
	}
	for _, e := range events {
		msg, ok := withoutLegacyCrashLog(e.Val)
		if !ok {
			continue
		}
		if err := s.db.Model(&models.Event{}).Where("id = ?", e.ID).UpdateColumn("message", msg).Error; err != nil {
			return err
		}
	}

	var servers []struct {
		ID  uint
		Val string
	}
	if err := s.db.Model(&models.Server{}).Select("id AS id", "status AS val").
		Where("(status LIKE ? OR status LIKE ?)", likeEnds, likeOOM).
		Scan(&servers).Error; err != nil {
		return err
	}
	for _, r := range servers {
		var st models.Status
		if err := json.Unmarshal([]byte(r.Val), &st); err != nil {
			continue
		}
		msg, ok := withoutLegacyCrashLog(st.Message)
		if !ok {
			continue
		}
		st.Message = msg
		// Only if it is still the status read: one the controller wrote
		// meanwhile is newer, and is not overwritten.
		if err := s.db.Model(&models.Server{}).Where("id = ? AND status = ?", r.ID, r.Val).
			Select("status").Updates(models.Server{Status: st}).Error; err != nil {
			return err
		}
	}
	return nil
}
