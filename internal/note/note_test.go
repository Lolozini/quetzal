package note

import (
	"encoding/json"
	"testing"
)

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAMessageReadsAsItsNotes(t *testing.T) {
	l := Of(
		Newf("failed", Params{"backup": 3}, "backup #%d failed", 3).Because(New("denied", "Access Denied")),
		Note{},
		New("late", "it was late"),
	)
	if got := l.String(); got != "backup #3 failed: Access Denied; it was late" {
		t.Errorf("message %q", got)
	}
	if got, want := jsonOf(t, l.Coded()),
		`[{"code":"failed","params":{"backup":3},"cause":[{"code":"denied"}]},{"code":"late"}]`; got != want {
		t.Errorf("notes %s, want %s", got, want)
	}
}

// Notes that say part of a message would pass for the whole of it.
func TestAMessageWithAnUncodedPartHasNoNotes(t *testing.T) {
	for name, l := range map[string]List{
		"beside": Of(New("a", "a"), Text("words from elsewhere")),
		"within": Of(New("a", "a").Because(Text("words from elsewhere"))),
		"alone":  Of(Text("a name")),
		"none":   nil,
	} {
		if got := l.Coded(); got != nil {
			t.Errorf("%s: notes %s, want none", name, jsonOf(t, got))
		}
		if v, err := l.Value(); err != nil || v != "" {
			t.Errorf("%s: stored as %q, %v", name, v, err)
		}
	}
}

func TestNotesAreReadBackWithTheirMessage(t *testing.T) {
	l := Of(New("a", "one").Because(New("b", "two")), New("c", "three"))
	v, err := l.Value()
	if err != nil {
		t.Fatal(err)
	}
	for _, stored := range []any{v, []byte(v.(string))} {
		var back List
		if err := back.Scan(stored); err != nil {
			t.Fatal(err)
		}
		again := Read(l.String(), back)
		if again.String() != l.String() || jsonOf(t, again.Coded()) != jsonOf(t, l.Coded()) {
			t.Errorf("read back as %q %s", again, jsonOf(t, again))
		}
	}
	old := Read("a message from before the codes", nil)
	if old.String() != "a message from before the codes" || old.Coded() != nil {
		t.Errorf("a message without notes: %q %v", old, old.Coded())
	}
	var kept List = Of(New("x", "x"))
	if err := kept.Scan(nil); err != nil || kept != nil {
		t.Errorf("a NULL left %v, %v", kept, err)
	}
}

func TestParamsAreChangedInACopy(t *testing.T) {
	l := Of(Newf("a", Params{"files": []string{"x", "y"}, "n": 1}, "a").Because(Newf("b", Params{"detail": "secret", "db": "s1"}, "b")))
	up := l.Map(func(s string) string { return s + "!" })
	if got, want := jsonOf(t, up), `[{"code":"a","params":{"files":["x!","y!"],"n":1},"cause":[{"code":"b","params":{"db":"s1!","detail":"secret!"}}]}]`; got != want {
		t.Errorf("mapped: %s, want %s", got, want)
	}
	if got, want := jsonOf(t, l.Without("detail")), `[{"code":"a","params":{"files":["x","y"],"n":1},"cause":[{"code":"b","params":{"db":"s1"}}]}]`; got != want {
		t.Errorf("without its detail: %s, want %s", got, want)
	}
	if got, want := jsonOf(t, l), `[{"code":"a","params":{"files":["x","y"],"n":1},"cause":[{"code":"b","params":{"db":"s1","detail":"secret"}}]}]`; got != want {
		t.Errorf("the original changed: %s", got)
	}
}

// The message holds what every note says: read with notes that still have their
// sentences, it said the last ones twice.
func TestReadSaysTheMessageOnce(t *testing.T) {
	notes := Of(New("a", "one"), New("b", "two"))
	l := Read(notes.String(), notes)
	if l.String() != "one; two" || len(l.Coded()) != 2 {
		t.Errorf("%q, %d notes", l, len(l.Coded()))
	}
	if notes.String() != "one; two" {
		t.Errorf("the notes read were changed: %q", notes)
	}
}
