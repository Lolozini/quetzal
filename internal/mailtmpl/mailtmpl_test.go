package mailtmpl

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/notify"
)

func TestInvitation(t *testing.T) {
	link := "https://panel.example/#invite=tok123"
	m, err := Invitation("", "alice", `Bob's <b>"world"</b>`, []string{"view", "files"}, link,
		time.Date(2026, 10, 9, 1, 2, 0, 0, time.UTC), true, "https://panel.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{link, "alice invited you", "View: its page", "Files: its files", "9 October 2026, 01:02 UTC", "create one", "panel.example"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, m.Text)
		}
	}
	// What the owner typed is text in the HTML, never markup.
	if strings.Contains(m.HTML, "<b>") || !strings.Contains(m.HTML, "&lt;b&gt;") {
		t.Error("the server name is not escaped in the HTML")
	}
	if !strings.Contains(m.HTML, `href="`+link+`"`) {
		t.Error("the button does not open the link")
	}
	// Both logos are referenced and sent.
	if len(m.Inline) != 2 {
		t.Fatalf("%d inline images, want the light and the dark logo", len(m.Inline))
	}
	for _, f := range m.Inline {
		if !strings.Contains(m.HTML, "cid:"+f.ID) || len(f.Data) == 0 {
			t.Errorf("image %s is not shown, or empty", f.ID)
		}
	}

	m, _ = Invitation("", "alice", "x", []string{"view"}, link, time.Now(), false, "")
	if strings.Contains(m.Text, "create one") {
		t.Error("offers an account the panel will not create")
	}
}

// Anyone who owns a server names it: the mail's subject, read before anything
// says who sent it, holds none of that text.
func TestAnInvitationsSubjectIsThePanelsOwn(t *testing.T) {
	const server = "Your account is suspended"
	for lang, want := range map[string]string{
		models.LangEnglish: "Invitation to a game server on Quetzal",
		models.LangFrench:  "Invitation à rejoindre un serveur de jeu sur Quetzal",
	} {
		m, err := Invitation(lang, "alice", server, []string{"view"}, "https://panel.example/#invite=x", time.Now(), false, "https://panel.example")
		if err != nil {
			t.Fatal(err)
		}
		if m.Subject != want {
			t.Errorf("%s: subject = %q, want %q", lang, m.Subject, want)
		}
		if !strings.Contains(m.Text, server) || !strings.Contains(m.HTML, server) {
			t.Errorf("%s: the body does not name the server", lang)
		}
	}
}

func TestPasswordReset(t *testing.T) {
	link := "https://panel.example/#reset=tok"
	m, err := PasswordReset("en", "carol", link, time.Hour, "https://panel.example/")
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Reset your Quetzal password" {
		t.Errorf("subject = %q", m.Subject)
	}
	for _, want := range []string{"Hi carol", link, "within the next hour", "panel.example"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, m.Text)
		}
	}
	if !strings.Contains(m.HTML, `href="`+link+`"`) {
		t.Error("the button does not open the link")
	}
}

func TestWithin(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Hour: "within the next hour", 3 * time.Hour: "within 3 hours", 7 * 24 * time.Hour: "within 7 days",
		24 * time.Hour: "within a day",
	} {
		if got := english.within(d); got != want {
			t.Errorf("within(%v) = %q, want %q", d, got, want)
		}
	}
}

var markup = regexp.MustCompile(`<[^>]*>`)

// Every mail says the same things in both languages: its values are all there,
// none is misplaced, and no English is left in the French one.
func TestMailsInFrench(t *testing.T) {
	const link, panel = "https://panel.example/#x=tok", "https://panel.example"
	perms := []string{models.PermView, models.PermPower, models.PermConsole, models.PermSchedules, models.PermBackups,
		models.PermFiles, models.PermSettings, models.PermDatabases, models.PermDelete}
	at := time.Date(2026, 8, 1, 9, 5, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		mail   func(lang string) (notify.Mail, error)
		values []string // in both languages
		french []string
	}{
		"reset": {func(l string) (notify.Mail, error) { return PasswordReset(l, "carol", link, time.Hour, panel) },
			[]string{"carol", link, "panel.example"}, []string{"Bonjour carol", "dans l’heure qui vient", "Choisir un nouveau mot de passe"}},
		"confirmation": {func(l string) (notify.Mail, error) {
			return EmailConfirmation(l, "carol", "c@example.org", link, 24*time.Hour, panel)
		}, []string{"carol", "c@example.org", link, "panel.example"}, []string{"Bonjour carol, le compte carol sur panel.example a indiqué cette adresse, c@example.org", "dans les 24 heures"}},
		"change": {func(l string) (notify.Mail, error) { return EmailChangeNotice(l, "carol", "new@example.org", panel) },
			[]string{"carol", "new@example.org", "panel.example"}, []string{"a demandé de remplacer l’adresse du compte par new@example.org"}},
		"removal": {func(l string) (notify.Mail, error) { return EmailChangeNotice(l, "carol", "", panel) },
			[]string{"carol", "panel.example"}, []string{"a demandé de retirer cette adresse du compte"}},
		"invitation": {func(l string) (notify.Mail, error) {
			return Invitation(l, "alice", "world", perms, link, at, true, panel)
		}, []string{"alice", "world", link, "panel.example"}, []string{"alice vous invite sur le serveur de jeu world", "Fichiers : ses fichiers", "1er août 2026 à 09:05 UTC", "créez-en un"}},
		"test": {func(l string) (notify.Mail, error) { return Test(l, "") }, nil, []string{"le panneau Quetzal", "fonctionnent"}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, lang := range []string{models.LangEnglish, models.LangFrench} {
				m, err := c.mail(lang)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(m.HTML, `<html lang="`+lang+`">`) {
					t.Errorf("%s: the HTML does not say its language", lang)
				}
				all := m.Subject + "\n" + m.Text + "\n" + m.HTML
				if strings.Contains(all, "%!") || strings.Contains(all, "%[") {
					t.Errorf("%s: a value is missing or misplaced:\n%s", lang, m.Text)
				}
				for _, v := range c.values {
					if !strings.Contains(m.Text, v) {
						t.Errorf("%s: the text lacks %q:\n%s", lang, v, m.Text)
					}
				}
				if lang != models.LangFrench {
					continue
				}
				for _, v := range c.french {
					if !strings.Contains(m.Text, v) {
						t.Errorf("the French text lacks %q:\n%s", v, m.Text)
					}
				}
				// The HTML says a sentence the text does not need. The slogan, a
				// trademark of sorts, stays as it is.
				_, body, _ := strings.Cut(m.HTML, "<body")
				words := strings.FieldsFunc(strings.ReplaceAll(m.Subject+" "+m.Text+" "+markup.ReplaceAllString("<body"+body, " "), "Game servers, run by Kubernetes.", ""),
					func(r rune) bool { return !unicode.IsLetter(r) })
				for _, w := range words {
					if slices.Contains([]string{"the", "you", "your", "this", "account", "address", "server", "password", "its"}, strings.ToLower(w)) {
						t.Errorf("English is left in the French mail (%q):\n%s", w, all)
					}
				}
			}
		})
	}
	if got := french.date(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)); got != "23 décembre 2026 à 00:00 UTC" {
		t.Errorf("date = %q", got)
	}
}
