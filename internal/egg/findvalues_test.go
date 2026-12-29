package egg

import (
	"maps"
	"testing"
)

// Every value an egg sets in a config file is kept, whatever the type of the
// others.
func TestConfigFileValuesOfAnyType(t *testing.T) {
	tm, err := ToTemplate([]byte(`{"name":"x","config":{"files":{"a.yml":{"parser":"yaml","find":{
		"port":"{{server.build.default.port}}","online-mode":true,"max":25,"ratio":0.5,"none":null,
		"servers.*.address":{"127.0.0.1":"{{config.docker.interface}}"}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(tm.ConfigFiles) != 1 {
		t.Fatalf("config files = %+v, want one", tm.ConfigFiles)
	}
	want := map[string]string{"port": "{{server.build.default.port}}", "online-mode": "true", "max": "25", "ratio": "0.5"}
	if got := tm.ConfigFiles[0].Find; !maps.Equal(got, want) {
		t.Errorf("find = %v, want %v", got, want)
	}
}
