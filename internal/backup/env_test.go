package backup

import (
	"os"
	"regexp"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/lolozini/quetzal/internal/models"
)

var envReference = regexp.MustCompile(`\$\$|\$\([^)]*\)`)

// podEnv is what a container finds in its environment for a variable, once
// Kubernetes has expanded its value: $$ is a $, $(NAME) another variable.
func podEnv(c corev1.Container, name string) string {
	return envReference.ReplaceAllStringFunc(envOf(c)[name].Value, func(ref string) string {
		if ref == "$$" {
			return "$"
		}
		return envOf(c)[ref[2:len(ref)-1]].Value
	})
}

// resticExpand reads a line of an exclude file as restic does: $NAME is a
// variable of its environment, $$ a dollar sign.
func resticExpand(line string, env map[string]string) string {
	return os.Expand(line, func(name string) string {
		if name == "$" {
			return "$"
		}
		return env[name]
	})
}

// A $ in an ignore list is a character of a file name, all the way to restic.
func TestADollarInAnIgnoreListStaysADollar(t *testing.T) {
	list := "a$HOME\nb${HOME}\nc$$HOME\nd$(HOME)\n[$HOME]"
	excludes, err := ResticExcludes(list, mountPath)
	if err != nil {
		t.Fatal(err)
	}
	c := BuildJob(Params{Slug: "s", BackupID: 1, Direction: models.DirBackup, Excludes: excludes}).Spec.Template.Spec.Containers[0]
	written := strings.Split(podEnv(c, excludesEnv), "\n")
	for i, name := range strings.Split(list, "\n") {
		got := resticExpand(written[i], map[string]string{"HOME": "expanded"})
		if want := mountPath + "/**/" + name; got != want {
			t.Errorf("restic reads %q, want %q", got, want)
		}
	}
}

// Nor is one in the name of a file to import.
func TestADollarInAnImportsPathStaysADollar(t *testing.T) {
	const path = "/dump$$1/$(DB_USER)$HOME.sql"
	c := BuildJob(Params{Slug: "s", BackupID: 1, Direction: models.DirDatabaseImport, ImportPath: path,
		Databases: []DatabaseParams{{Name: "db", User: "expanded"}}}).Spec.Template.Spec.Containers[0]
	if got := podEnv(c, "IMPORT_PATH"); got != path {
		t.Errorf("the import reads %q, want %q", got, path)
	}
}

// The same with restic itself: a pattern leaves out the file of that name, not
// the one named after the value of a variable.
func TestResticReadsADollarAsADollar(t *testing.T) {
	run, _ := realRestic(t)
	excludes, err := ResticExcludes("$NAME", mountPath)
	if err != nil {
		t.Fatal(err)
	}
	c := BuildJob(Params{Slug: "dollar", BackupID: 1, Direction: models.DirBackup, Excludes: excludes}).Spec.Template.Spec.Containers[0]
	quoted := "'" + strings.ReplaceAll(podEnv(c, excludesEnv), "'", `'\''`) + "'"
	out, err := run("cd " + mountPath + "\ntouch '$NAME' value\nexport NAME=value\nexport " + excludesEnv + "=" + quoted + "\n" +
		c.Command[2] + "\nrestic ls latest\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "/value\n") || strings.Contains(out, "/$NAME\n") {
		t.Errorf("the snapshot should hold value, not $NAME:\n%s", out)
	}
	_ = os.Remove(excludesFile)
}
