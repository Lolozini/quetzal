// Package mailtmpl renders the mails the panel sends to people — a password
// reset, an invitation, the settings test — in Quetzal's colours (docs/brand):
// Crème by default, Nuit for a reader in dark mode. Each comes with a text
// version, which is what a client that shows no HTML displays.
//
// A mail is written in the language of the account it is for (models.User.Lang):
// English, or French. An account that never said gets English.
//
// The logos are PNG renderings of docs/brand/quetzal-lockup.svg and
// quetzal-lockup-dark.svg at 336×83 (twice the size they are shown at), since
// mail clients do not display SVG. To render them again:
//
//	google-chrome --headless=new --default-background-color=00000000 \
//	  --window-size=336,83 --screenshot=lockup.png page.html
//
// where page.html shows the SVG at 336×83 on a transparent background.
package mailtmpl

import (
	"bytes"
	"embed"
	"fmt"
	htmltemplate "html/template"
	"net/url"
	"strconv"
	"strings"
	texttemplate "text/template"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/notify"
)

//go:embed layout.html layout.txt lockup.png lockup-dark.png
var files embed.FS

var (
	htmlLayout = htmltemplate.Must(htmltemplate.ParseFS(files, "layout.html"))
	textLayout = texttemplate.Must(texttemplate.ParseFS(files, "layout.txt"))
)

const (
	logoID     = "lockup@quetzal"
	logoDarkID = "lockup-dark@quetzal"
)

// Item is a line of a list: a term and what it means.
type Item struct{ Term, Detail string }

// Action is the mail's one button, and the address it opens.
type Action struct{ Label, URL string }

type content struct {
	Lang      string
	Colon     string // French sets a space before it
	Subject   string
	Preheader string // the line clients show next to the subject
	Heading   string
	Intro     []string
	Items     []Item
	Action    *Action
	Fallback  string // before the button's address, for a client that shows no button
	After     []string
	Footer    []string

	LogoID, LogoDarkID string
}

func render(l language, c content) (notify.Mail, error) {
	c.Lang, c.Colon = string(l), l.say(":", " :")
	c.LogoID, c.LogoDarkID = logoID, logoDarkID
	c.Fallback = l.say("If the button does not work, paste this address into your browser:",
		"Si le bouton ne fonctionne pas, collez cette adresse dans votre navigateur :")
	var h, t bytes.Buffer
	if err := htmlLayout.Execute(&h, c); err != nil {
		return notify.Mail{}, err
	}
	if err := textLayout.Execute(&t, c); err != nil {
		return notify.Mail{}, err
	}
	light, err := files.ReadFile("lockup.png")
	if err != nil {
		return notify.Mail{}, err
	}
	dark, err := files.ReadFile("lockup-dark.png")
	if err != nil {
		return notify.Mail{}, err
	}
	return notify.Mail{
		Subject: c.Subject,
		Text:    t.String(),
		HTML:    h.String(),
		Inline: []notify.Inline{
			{ID: logoID, Name: "quetzal.png", ContentType: "image/png", Data: light},
			{ID: logoDarkID, Name: "quetzal-dark.png", ContentType: "image/png", Data: dark},
		},
	}, nil
}

// language is one the mails are written in.
type language string

const (
	english language = models.LangEnglish
	french  language = models.LangFrench
)

// languageOf is the language to write in for an account whose language is lang.
func languageOf(lang string) language {
	if lang == models.LangFrench {
		return french
	}
	return english
}

// say picks the wording. Both are written side by side, so that one is not
// changed without the other.
func (l language) say(en, fr string) string {
	if l == french {
		return fr
	}
	return en
}

// sayf is say with values, which both wordings take in the same order (or by
// index, "%[2]s").
func (l language) sayf(en, fr string, a ...any) string {
	return fmt.Sprintf(l.say(en, fr), a...)
}

// panelHost names the panel by the host of its public address, or plainly
// when it has none.
func (l language) panelHost(publicURL string) string {
	if h := host(publicURL); h != "" {
		return h
	}
	return l.say("the Quetzal panel", "le panneau Quetzal")
}

func host(publicURL string) string {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil {
		return ""
	}
	return u.Host
}

// sentBy is the footer line that says where a mail comes from.
func (l language) sentBy(publicURL string) string {
	if h := host(publicURL); h != "" {
		return l.sayf("Sent by the Quetzal panel at %s.", "Envoyé par le panneau Quetzal de %s.", h)
	}
	return l.say("Sent by a Quetzal panel.", "Envoyé par un panneau Quetzal.")
}

// within says how long a link lasts, as a person says it.
func (l language) within(d time.Duration) string {
	switch {
	case d == time.Hour:
		return l.say("within the next hour", "dans l’heure qui vient")
	case d == 24*time.Hour:
		return l.say("within a day", "dans les 24 heures")
	case d%(24*time.Hour) == 0:
		return l.sayf("within %d days", "dans les %d jours", d/(24*time.Hour))
	case d%time.Hour == 0:
		return l.sayf("within %d hours", "dans les %d heures", d/time.Hour)
	}
	return l.say("within ", "dans un délai de ") + d.String()
}

var frenchMonths = [...]string{"janvier", "février", "mars", "avril", "mai", "juin",
	"juillet", "août", "septembre", "octobre", "novembre", "décembre"}

// date writes a moment in UTC: the panel does not know the reader's zone.
func (l language) date(t time.Time) string {
	t = t.UTC()
	if l == french {
		day := strconv.Itoa(t.Day())
		if t.Day() == 1 {
			day = "1er"
		}
		return fmt.Sprintf("%s %s %d à %s UTC", day, frenchMonths[t.Month()-1], t.Year(), t.Format("15:04"))
	}
	return t.Format("2 January 2006, 15:04 UTC")
}

// PasswordReset is the mail sent when someone asks for a new password.
func PasswordReset(lang, username, link string, valid time.Duration, publicURL string) (notify.Mail, error) {
	l := languageOf(lang)
	host := l.panelHost(publicURL)
	return render(l, content{
		Subject:   l.say("Reset your Quetzal password", "Réinitialisez votre mot de passe Quetzal"),
		Preheader: l.sayf("A link to choose a new password, %s.", "Un lien pour choisir un nouveau mot de passe, %s.", l.within(valid)),
		Heading:   l.say("Reset your password", "Réinitialisez votre mot de passe"),
		Intro: []string{
			l.sayf("Hi %s, someone asked to reset the password of your account on %s. If it was you, choose a new one:",
				"Bonjour %s, quelqu’un a demandé à réinitialiser le mot de passe de votre compte sur %s. Si c’est vous, choisissez-en un nouveau :", username, host),
		},
		Action: &Action{Label: l.say("Choose a new password", "Choisir un nouveau mot de passe"), URL: link},
		After: []string{
			l.sayf("The link works once, %s. Choosing a new password signs you out everywhere.",
				"Le lien fonctionne une seule fois, %s. Choisir un nouveau mot de passe vous déconnecte partout.", l.within(valid)),
			l.say("If you did not ask for this, ignore this email: your password stays as it is.",
				"Si vous n’avez rien demandé, ignorez cet e-mail : votre mot de passe ne change pas."),
		},
		Footer: []string{l.sentBy(publicURL), l.sayf("It went to the address of the account %s.", "Il est adressé au compte %s.", username)},
	})
}

// EmailConfirmation is the mail that confirms an account's address.
func EmailConfirmation(lang, username, address, link string, valid time.Duration, publicURL string) (notify.Mail, error) {
	l := languageOf(lang)
	host := l.panelHost(publicURL)
	return render(l, content{
		Subject:   l.say("Confirm your email address on Quetzal", "Confirmez votre adresse e-mail sur Quetzal"),
		Preheader: l.sayf("A link to confirm %s, %s.", "Un lien pour confirmer %s, %s.", address, l.within(valid)),
		Heading:   l.say("Confirm your email address", "Confirmez votre adresse e-mail"),
		Intro: []string{
			l.sayf("Hi %[1]s, the account %[1]s on %[2]s gave this address, %[3]s, as its own. If it was you, confirm it:",
				"Bonjour %[1]s, le compte %[1]s sur %[2]s a indiqué cette adresse, %[3]s, comme la sienne. Si c’est vous, confirmez-la :", username, host, address),
		},
		Action: &Action{Label: l.say("Confirm this address", "Confirmer cette adresse"), URL: link},
		After: []string{
			l.sayf("The link works once, %s. Until then the account keeps the address it had, and password resets go there.",
				"Le lien fonctionne une seule fois, %s. D’ici là, le compte garde l’adresse qu’il avait, et les réinitialisations de mot de passe y sont envoyées.", l.within(valid)),
			l.say("If you did not ask for this, ignore this email: the address stays out of the account.",
				"Si vous n’avez rien demandé, ignorez cet e-mail : l’adresse ne sera pas associée au compte."),
		},
		Footer: []string{l.sentBy(publicURL)},
	})
}

// EmailChangeNotice tells an account's current address that the account is being
// given another one (or none, when next is empty).
func EmailChangeNotice(lang, username, next, publicURL string) (notify.Mail, error) {
	l := languageOf(lang)
	host := l.panelHost(publicURL)
	what := l.say("to remove this address from the account", "de retirer cette adresse du compte")
	if next != "" {
		what = l.sayf("to change the address of the account to %s", "de remplacer l’adresse du compte par %s", next)
	}
	return render(l, content{
		Subject:   l.say("The email address of your Quetzal account is being changed", "L’adresse e-mail de votre compte Quetzal est en cours de changement"),
		Preheader: l.sayf("A request %s.", "Une demande %s.", what),
		Heading:   l.say("Your account's address is being changed", "L’adresse de votre compte est en cours de changement"),
		Intro: []string{
			l.sayf("Hi %[1]s, someone signed in to the account %[1]s on %[2]s with its password asked %[3]s.",
				"Bonjour %[1]s, une personne connectée au compte %[1]s sur %[2]s avec son mot de passe a demandé %[3]s.", username, host, what),
		},
		After: []string{
			l.say("If it was you, there is nothing to do. The new address has to confirm it before it replaces this one, and password resets keep coming here until then.",
				"Si c’est vous, il n’y a rien à faire. La nouvelle adresse doit être confirmée avant de remplacer celle-ci ; d’ici là, les réinitialisations de mot de passe arrivent toujours ici."),
			l.say("If it was not you, change the account's password now: that ends every session. Then look at the account's API keys and SFTP keys.",
				"Si ce n’est pas vous, changez tout de suite le mot de passe du compte : cela ferme toutes les sessions. Vérifiez ensuite les clés d’API et les clés SFTP du compte."),
		},
		Footer: []string{l.sentBy(publicURL)},
	})
}

// EmailChangedNotice tells the address an account had that an administrator gave
// the account another one (or none, when next is empty).
func EmailChangedNotice(lang, username, next, publicURL string) (notify.Mail, error) {
	l := languageOf(lang)
	host := l.panelHost(publicURL)
	what := l.say("removed this address from the account", "a retiré cette adresse du compte")
	if next != "" {
		what = l.sayf("replaced this address by %s on the account", "a remplacé cette adresse par %s pour le compte", next)
	}
	return render(l, content{
		Subject:   l.say("The email address of your Quetzal account was changed", "L’adresse e-mail de votre compte Quetzal a été changée"),
		Preheader: l.sayf("An administrator %s.", "Un administrateur %s.", what),
		Heading:   l.say("Your account's address was changed", "L’adresse de votre compte a été changée"),
		Intro: []string{
			l.sayf("Hi %[1]s, an administrator of %[2]s %[3]s %[1]s.",
				"Bonjour %[1]s, un administrateur de %[2]s %[3]s %[1]s.", username, host, what),
		},
		After: []string{
			l.say("Password resets no longer come here. If you did not expect this, ask the panel's administrators, and set your own address again from your account page.",
				"Les réinitialisations de mot de passe n’arrivent plus ici. Si vous ne vous y attendiez pas, demandez aux administrateurs du panneau, et remettez votre adresse depuis la page de votre compte."),
		},
		Footer: []string{l.sentBy(publicURL)},
	})
}

// permissionHelp is each permission's name and what it allows, worded as in the
// panel.
var permissionHelp = map[string]struct{ en, frTerm, fr string }{
	models.PermView:      {"its page: state, address, usage, backups, schedules and activity", "Consultation", "sa page : état, adresse, utilisation, sauvegardes, planifications et activité"},
	models.PermPower:     {"start, stop, restart and kill it", "Alimentation", "le démarrer, l’arrêter, le redémarrer et forcer son arrêt"},
	models.PermConsole:   {"its live console and setup log, commands included", "Console", "sa console en direct et son journal d’installation, commandes comprises"},
	models.PermSchedules: {"its scheduled tasks, within the other permissions", "Planifications", "ses tâches planifiées, dans la limite des autres permissions"},
	models.PermBackups:   {"take, restore and delete backups", "Sauvegardes", "faire, restaurer et supprimer des sauvegardes"},
	models.PermFiles:     {"its files, from the panel and over SFTP", "Fichiers", "ses fichiers, depuis le panneau et en SFTP"},
	models.PermSettings:  {"its variables, resources, ports, exposure, hibernation, reinstall", "Réglages", "ses variables, ressources, ports, exposition, hibernation, réinstallation"},
	models.PermDatabases: {"its databases and their passwords", "Bases de données", "ses bases de données et leurs mots de passe"},
	models.PermDelete:    {"delete it", "Suppression", "le supprimer"},
}

func (l language) permission(p string) Item {
	help, known := permissionHelp[p]
	if l == french && known {
		return Item{Term: help.frTerm, Detail: help.fr}
	}
	term := p
	if term != "" {
		term = strings.ToUpper(term[:1]) + term[1:]
	}
	return Item{Term: term, Detail: help.en}
}

// Invitation is the mail that invites someone to a server.
func Invitation(lang, from, server string, perms []string, link string, expires time.Time, signup bool, publicURL string) (notify.Mail, error) {
	l := languageOf(lang)
	host := l.panelHost(publicURL)
	items := make([]Item, 0, len(perms))
	for _, p := range perms {
		items = append(items, l.permission(p))
	}
	how := l.say("Accept it from your account on this panel, or create one from the link.",
		"Acceptez-la depuis votre compte sur ce panneau, ou créez-en un depuis le lien.")
	if !signup {
		how = l.say("Accept it from your account on this panel.", "Acceptez-la depuis votre compte sur ce panneau.")
	}
	return render(l, content{
		// Whoever named the server is not who a subject seems to come from: the
		// name stays in the body, under the account that sends it.
		Subject:   l.say("Invitation to a game server on Quetzal", "Invitation à rejoindre un serveur de jeu sur Quetzal"),
		Preheader: l.sayf("%s invited you to the game server %s.", "%s vous invite sur le serveur de jeu %s.", from, server),
		Heading:   l.sayf("You are invited to %s", "Invitation à rejoindre %s", server),
		Intro: []string{
			l.sayf("%s invited you to the game server %s on %s, with access to:", "%s vous invite sur le serveur de jeu %s de %s, avec accès à :", from, server, host),
		},
		Items:  items,
		Action: &Action{Label: l.say("See the invitation", "Voir l’invitation"), URL: link},
		After: []string{
			how + l.sayf(" The link works once, until %s.", " Le lien fonctionne une seule fois, jusqu’au %s.", l.date(expires)),
			l.say("If you were not expecting it, ignore this email: nothing happens unless you accept.",
				"Si vous ne l’attendiez pas, ignorez cet e-mail : rien ne se passe tant que vous n’acceptez pas."),
		},
		Footer: []string{l.sentBy(publicURL), l.sayf("It came to this address because %s entered it.", "Il arrive à cette adresse parce que %s l’a saisie.", from)},
	})
}

// Test is the mail an administrator sends to check the email settings. It
// looks like the others, so that it also shows how they will read.
func Test(lang, publicURL string) (notify.Mail, error) {
	l := languageOf(lang)
	return render(l, content{
		Subject:   l.say("Quetzal test email", "E-mail de test de Quetzal"),
		Preheader: l.say("Your email settings work.", "Vos réglages d’e-mail fonctionnent."),
		Heading:   l.say("Email works", "L’envoi d’e-mails fonctionne"),
		Intro: []string{
			l.sayf("This is a test from %s. Your email settings work: password resets and invitations will look like this.",
				"Ceci est un test de %s. Vos réglages d’e-mail fonctionnent : les réinitialisations de mot de passe et les invitations ressembleront à ceci.", l.panelHost(publicURL)),
		},
		Footer: []string{l.sentBy(publicURL), l.say("An administrator asked for it in the email settings.", "Un administrateur l’a demandé dans les réglages d’e-mail.")},
	})
}
