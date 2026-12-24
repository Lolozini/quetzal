package backup

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/lolozini/quetzal/internal/models"
)

// kubeExpand is the kubelet's expansion of a value: $(NAME) is replaced when
// NAME is known, $$ is a dollar sign, the rest is left as it is.
func kubeExpand(in string, env map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(in); i++ {
		if in[i] != '$' || i+1 >= len(in) {
			b.WriteByte(in[i])
			continue
		}
		switch in[i+1] {
		case '$':
			b.WriteByte('$')
			i++
		case '(':
			end := strings.IndexByte(in[i+2:], ')')
			if end < 0 {
				b.WriteByte('$')
				continue
			}
			name := in[i+2 : i+2+end]
			if v, ok := env[name]; ok {
				b.WriteString(v)
			} else {
				b.WriteString("$(" + name + ")")
			}
			i += 2 + end
		default:
			b.WriteByte('$')
		}
	}
	return b.String()
}

// What a server's users write -- an ignore list, the path of an SQL file --
// reaches a Job's containers as they wrote it: nothing of the operation's
// Secret, restic's password and the keys of the object store, is put in its
// place by the kubelet, in a variable, a command or an argument.
func TestNoUserTextIsExpandedInAJobsContainers(t *testing.T) {
	secrets := map[string]string{
		"RESTIC_PASSWORD": "SENTINEL-restic", "AWS_ACCESS_KEY_ID": "SENTINEL-access",
		"AWS_SECRET_ACCESS_KEY": "SENTINEL-secret", "RESTIC_REPOSITORY": "SENTINEL-repository",
	}
	open, shut := "$"+"(", ")"
	var hostile []string
	for k := range secrets {
		hostile = append(hostile, open+k+shut, "$"+open+k+shut, "$$"+open+k+shut, "x"+open+k+shut+"y")
	}
	for _, k := range []string{"QUETZAL_DB_0_PASSWORD", "DB_PASSWORD", "MARIADB_PWD", "MYSQL_PWD"} {
		hostile = append(hostile, open+k+shut)
	}
	text := strings.Join(hostile, "\n")
	db := DatabaseParams{Name: "s1_db", Host: "db.example", Port: 3306, User: "u1", Password: "SENTINEL-dbpassword", Image: "mariadb:12", TLSMode: "verify", TLSCA: text}
	target := func(p Params) Params {
		p.Repository, p.RepoPassword = secrets["RESTIC_REPOSITORY"], secrets["RESTIC_PASSWORD"]
		p.AccessKey, p.SecretKey = secrets["AWS_ACCESS_KEY_ID"], secrets["AWS_SECRET_ACCESS_KEY"]
		return p
	}
	for _, p := range []Params{
		target(Params{Slug: "srv", BackupID: 1, Direction: models.DirBackup, Excludes: text, Databases: []DatabaseParams{db}}),
		target(Params{Slug: "srv", BackupID: 2, SourceID: 1, Direction: models.DirRestore, Excludes: text, Databases: []DatabaseParams{db}}),
		{Slug: "srv", BackupID: 3, Direction: models.DirDatabaseImport, ImportPath: text, Databases: []DatabaseParams{db}},
	} {
		p.Namespace, p.Image = "ns", "restic"
		secret := BuildSecret(p).StringData
		spec := BuildJob(p).Spec.Template.Spec
		for _, c := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
			env := map[string]string{}
			fromSecret := map[string]bool{}
			if len(c.EnvFrom) > 0 {
				for k, v := range secret {
					env[k], fromSecret[k] = v, true
				}
			}
			for _, e := range c.Env {
				if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
					env[e.Name], fromSecret[e.Name] = secret[e.ValueFrom.SecretKeyRef.Key], true
					continue
				}
				env[e.Name] = kubeExpand(e.Value, env)
			}
			leaked := func(where, v string) {
				if strings.Contains(v, "SENTINEL-") {
					t.Errorf("%s of %s, container %s, holds a secret: %.80q", where, p.Direction, c.Name, v)
				}
			}
			for k, v := range env {
				if !fromSecret[k] {
					leaked("variable "+k, v)
				}
			}
			for _, a := range append(append([]string{}, c.Command...), c.Args...) {
				leaked("the command", kubeExpand(a, env))
			}
			// And the text is the user's, to the byte.
			for _, e := range c.Env {
				if (e.Name == excludesEnv || e.Name == "IMPORT_PATH" || e.Name == "DB_TLS_CA") && env[e.Name] != text {
					t.Errorf("%s of %s reads %.60q, not what was written", e.Name, p.Direction, env[e.Name])
				}
			}
		}
	}
}
