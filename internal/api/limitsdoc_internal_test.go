package api

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/models"
)

// docs/LIMITS.md says what the code does: its numbers, and the codes a client
// gets.
func TestLimitsAreDocumentedAsTheyAre(t *testing.T) {
	b, err := os.ReadFile("../../docs/LIMITS.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	n := func(format string, a ...any) string { return fmt.Sprintf(format, a...) }
	for _, row := range []string{
		n("| SSH keys | %d | `ssh_key_limit_reached` |", models.MaxSSHKeysPerUser),
		n("| One SSH key | %d KiB |", maxSSHKeyBytes>>10),
		n("| API keys | %d | `api_key_limit_reached` |", models.MaxAPIKeysPerUser),
		n("| Email address | %d characters |", maxEmailLength),
		n("| Unfinished uploads | %d |", maxOpenUploads),
		n("| File operations under way | %d |", maxFileRequests),
		n("| Consoles open | %d |", maxConsoles),
		n("| One variable | %d KiB |", maxVariableBytes>>10),
		n("| All variables together | %d KiB |", maxVariablesBytes>>10),
		n("| Startup command | %d KiB |", maxStartupBytes>>10),
		n("| Servers it may reach | %d |", maxReaches),
		n("| Open invitations | %d |", maxOpenInvites),
		n("| Copies, archives and extractions under way on a server | %d for an account, %d in all |", maxFileJobsEach, maxFileJobs),
		n("| One uploaded file | %d GiB |", maxUploadSize>>30),
		n("| Name of a file | %d bytes |", maxNameBytes),
		n("| Databases of a server | %d | `database_limit_reached` |", models.MaxDatabasesPerServer),
		n("| Connections open with one database's account | %d |", models.MaxDatabaseConnections),
		n("read up to %d MiB", cluster.MaxResponse>>20),
		n("| Schedules of a server | %d |", models.MaxSchedulesPerServer),
		n("| Tasks of a schedule | %d |", models.MaxScheduleTasks),
		n("| Name of a schedule | %d characters |", models.MaxScheduleNameLen),
		n("| Cron expression | %d characters |", models.MaxScheduleCronLen),
		n("| Command of a task | %d characters |", models.MaxScheduleCommandLen),
		n("| Backups a schedule keeps | %d |", models.MaxScheduleKeepLast),
		n("| Backups of a server waiting to run | %d |", models.MaxPendingBackups),
		n("| Channels of a server | %d |", models.MaxChannelsPerServer),
		n("| Global channels | %d |", models.MaxGlobalChannels),
		n("| Name of a channel | %d characters |", models.MaxChannelNameLength),
		n("| One setting of a channel | %d characters |", models.MaxChannelSettingLength),
		n("| A template | %d MiB |", maxTemplateBody>>20),
		n("| One regular expression | %d bytes, %d steps", models.MaxPatternLen, models.MaxPatternSize),
		n("| \"Done\" lines | %d |", models.MaxDoneLines),
	} {
		if !strings.Contains(doc, row) {
			t.Errorf("docs/LIMITS.md does not say %q", row)
		}
	}

	spec, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var known []string
	for _, m := range regexp.MustCompile(`(?m)^ +- ([a-z0-9_]+)$`).FindAllStringSubmatch(string(spec), -1) {
		known = append(known, m[1])
	}
	for _, m := range regexp.MustCompile("`([a-z][a-z0-9]*(?:_[a-z0-9]+)+)`").FindAllStringSubmatch(doc, -1) {
		if !slices.Contains(known, m[1]) {
			t.Errorf("docs/LIMITS.md names %s, which the API does not answer", m[1])
		}
	}
}
