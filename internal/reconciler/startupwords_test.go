package reconciler

import (
	"sort"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// Which variables a startup command does not hold to one argument: those outside
// quotes, and all of them as soon as the command is more than words and quotes.
func TestSplitVariables(t *testing.T) {
	for cmd, want := range map[string]string{
		`game`: "",
		`java -Xmx{{SERVER_MEMORY}}M -jar {{JAR}}`:                                         "JAR SERVER_MEMORY",
		`java -jar "{{JAR}}" $EXTRA`:                                                       "EXTRA",
		`./game -name "{{A}} by {{B}}" -port {{C}}`:                                        "C",
		`./game "{{A}}" && ./next "{{B}}" {{C}}`:                                           "C",
		`export PATH=./lib:$PATH; ./game -name "{{A}}" -x {{B}}`:                           "B PATH",
		`X="{{A}}"; ./game $X "{{B}}"`:                                                     "A B X",
		`export "X=-a {{A}}"; ./game $X`:                                                   "A X",
		`export "X"="{{A}}"; ./game $X`:                                                    "A X",
		`export X"={{A}}"; ./game $X`:                                                      "A X",
		`export SteamAppId=1; LD_LIBRARY_PATH=./lib:$LD_LIBRARY_PATH ./game -name "{{A}}"`: "LD_LIBRARY_PATH",
		`export "X={{A}}"; ./game $X`:                                                      "A X",
		`X=a"{{A}}"; ./game $X`:                                                            "A X",
		`X="a""{{A}}"; ./game $X`:                                                          "A X",
		`JAVA_TOOL_OPTIONS="{{A}}" java -jar "{{B}}"`:                                      "A",
		`export OPTS="-a {{A}}"; ./start`:                                                  "A",
		`LD_PRELOAD="{{A}}" ./game --name="{{B}}"`:                                         "A",
		`for x in "{{A}}"; do game $x; done`:                                               "A x",
		`set -- "{{A}}"; game $1`:                                                          "A",
		`node -e "{{A}}"`:                                                                  "A",
		`. ./"{{A}}"`:                                                                      "A",
		// Read again as shell, or quoted in a way not worth following.
		`eval "game {{A}}"`:                     "A",
		`bash -c "game {{A}}"`:                  "A",
		`sh -c 'game "{{A}}"'`:                  "A",
		"game \"`echo {{A}}`\"":                 "A",
		`game "$(echo {{A}})"`:                  "A",
		`echo $(( {{A}} ))`:                     "A",
		`game "${!A}"`:                          "A",
		`game \"{{A}}\"`:                        "A",
		"game # it is \"\ngame {{A}} \"{{B}}\"": "A B",
		`if [ "{{A}}" = 1 ]; then game; fi`:     "A",
		`game "${A:-x}" "{{B}}"`:                "A B",
		"cat <<E\n{{A}}\nE":                     "A",
	} {
		var got []string
		for v := range SplitVariables(&models.Server{}, &models.Template{Startup: cmd}) {
			got = append(got, v)
		}
		sort.Strings(got)
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", cmd, got, want)
		}
	}
	if got := SplitVariables(&models.Server{Startup: `own {{A}}`}, &models.Template{Startup: `game "{{A}}"`}); !got["A"] {
		t.Error("a server's own startup command is not the one looked at")
	}
}
