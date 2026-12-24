// Package note gives what the panel says of a server, an operation or an action
// a stable code.
//
// A status message or a line of the activity was an English sentence and nothing
// else: the panel could not show it in another language, and a client that had
// to tell one cause from another compared sentences. The sentence stays, for
// people and for the clients that read it; the notes beside it are what a
// program reads. It is to messages what apierr is to refusals.
package note

import (
	"bytes"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Params are the values a note's sentence holds. They end up as JSON.
type Params map[string]any

// Note is one thing said. Code is snake_case, is part of the API (openapi.yaml
// lists it) and never changes meaning; the sentence may be reworded.
type Note struct {
	Code   string `json:"code"`
	Params Params `json:"params,omitempty"`
	// Cause is why, when the note reports something another note explains.
	Cause List `json:"cause,omitempty"`

	text string
	// of is, on the first note of a list, the mark of the message it is stored
	// beside (see Beside and For).
	of string
}

// New is a note that always reads the same.
func New(code, text string) Note { return Note{Code: code, text: text} }

// Newf is a note whose sentence holds values, given again in params.
func Newf(code string, params Params, format string, a ...any) Note {
	return Note{Code: code, Params: params, text: fmt.Sprintf(format, a...)}
}

// Text is a sentence nobody gave a code: words from elsewhere, or a message
// stored before the codes. What holds one is stored and answered without notes,
// and is read as the sentence it is.
func Text(text string) Note { return Note{text: text} }

// Because is the note, followed by its cause.
func (n Note) Because(cause ...Note) Note {
	l := List(cause).kept()
	if len(l) == 0 {
		return n
	}
	n.Cause = l
	n.text += ": " + l.String()
	return n
}

func (n Note) String() string { return n.text }

// Error lets a note end an operation that cannot go on.
func (n Note) Error() string { return n.text }

// Read is a message and its notes, as a list again. The message is the whole of
// what they say, whatever sentences they hold.
func Read(message string, notes List) List {
	if len(notes) == 0 {
		return Of(Text(message))
	}
	out := append(List(nil), notes...)
	for i := range out {
		out[i].text = ""
	}
	out[0].text = message
	return out
}

// List is what is said at once, in order.
type List []Note

// Of is the list of the notes that say something.
func Of(notes ...Note) List { return List(notes).kept() }

func (l List) kept() List {
	var out List
	for _, n := range l {
		if n.Code != "" || n.text != "" {
			out = append(out, n)
		}
	}
	return out
}

// And is the list with others after it.
func (l List) And(others ...Note) List {
	return append(append(List(nil), l...), others...).kept()
}

// String is the message: the sentences, in order.
func (l List) String() string {
	parts := make([]string, 0, len(l))
	for _, n := range l {
		if n.text != "" {
			parts = append(parts, n.text)
		}
	}
	return strings.Join(parts, "; ")
}

// Coded is the list as it is stored and answered: nil unless every note of it
// has a code. Part of a message would pass for the whole of it.
func (l List) Coded() List {
	for _, n := range l {
		if n.Code == "" || (len(n.Cause) > 0 && n.Cause.Coded() == nil) {
			return nil
		}
	}
	return l
}

// Map is the list with f applied to the text of its params, causes included.
func (l List) Map(f func(string) string) List {
	return l.each(func(n Note) Note {
		p := make(Params, len(n.Params))
		for k, v := range n.Params {
			p[k] = mapText(v, f)
		}
		if n.Params != nil {
			n.Params = p
		}
		return n
	})
}

func mapText(v any, f func(string) string) any {
	switch v := v.(type) {
	case string:
		return f(v)
	case []string:
		out := make([]string, len(v))
		for i := range v {
			out[i] = f(v[i])
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = mapText(v[i], f)
		}
		return out
	}
	return v
}

// Without is the list with a param taken out of its notes, causes included.
func (l List) Without(param string) List {
	return l.each(func(n Note) Note {
		if _, ok := n.Params[param]; !ok {
			return n
		}
		p := make(Params, len(n.Params))
		for k, v := range n.Params {
			if k != param {
				p[k] = v
			}
		}
		n.Params = p
		return n
	})
}

func (l List) each(f func(Note) Note) List {
	if l == nil {
		return nil
	}
	out := make(List, len(l))
	for i, n := range l {
		out[i] = f(n)
		out[i].Cause = n.Cause.each(f)
	}
	return out
}

// GormDataType is the kind of column a list is kept in.
func (List) GormDataType() string { return "text" }

// Value stores the list as JSON, and none as an empty text. Before the JSON is
// the mark of the message the list is stored beside, when it has one (Beside).
func (l List) Value() (driver.Value, error) {
	l = l.Coded()
	if len(l) == 0 {
		return "", nil
	}
	b, err := json.Marshal([]Note(l))
	return l[0].of + string(b), err
}

// Beside is the list as it is stored beside message, a text of its own column
// that says the same: marked as that message's, for For to tell later.
func (l List) Beside(message string) List {
	if len(l) == 0 {
		return l
	}
	l = append(List(nil), l...)
	l[0].of = mark(message)
	return l
}

// For is the list when it was stored with message, and none when the message
// has changed since. A version from before the notes, run again over the
// database, rewrites a message and leaves the notes beside it; back on a later
// one they would be read as what the new message says -- a backup that failed
// shown as the one that had completed. A list stored with no mark is believed.
func (l List) For(message string) List {
	if len(l) == 0 || l[0].of == "" || l[0].of == mark(message) {
		return l
	}
	return nil
}

// mark tells one message from another in sixteen characters.
func mark(message string) string {
	sum := sha256.Sum256([]byte(message))
	return hex.EncodeToString(sum[:8])
}

// Scan reads what Value stored.
func (l *List) Scan(v any) error {
	var b []byte
	switch v := v.(type) {
	case nil:
	case string:
		b = []byte(v)
	case []byte:
		b = v
	default:
		return errors.New("notes: not text")
	}
	*l = nil
	if len(b) == 0 {
		return nil
	}
	of := ""
	if i := bytes.IndexByte(b, '['); i > 0 {
		of, b = string(b[:i]), b[i:]
	}
	if err := json.Unmarshal(b, (*[]Note)(l)); err != nil || len(*l) == 0 {
		return err
	}
	(*l)[0].of = of
	return nil
}
