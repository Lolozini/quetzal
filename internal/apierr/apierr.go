// Package apierr gives the errors a client is answered with a stable code.
//
// The API answered an English sentence and nothing else, so a client that had to
// tell one refusal from another -- the panel, to translate it -- compared
// sentences, and rewording one broke it. The sentence stays, for people and for
// the clients that read it; the code beside it is what a program compares.
package apierr

import "fmt"

// Params are the values a coded error's sentence was built with (a limit, a
// variable's name), so that a client can build the sentence again in another
// language.
type Params map[string]any

// Error is an error with a stable code. Code is snake_case, is part of the API
// (it is listed in openapi.yaml) and never changes meaning; Message may be
// reworded.
type Error struct {
	Code    string
	Message string
	Params  Params
}

func (e *Error) Error() string { return e.Message }

// New is an error that always reads the same.
func New(code, message string) *Error { return &Error{Code: code, Message: message} }

// Newf is an error whose sentence holds values, given again in params.
func Newf(code string, params Params, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...), Params: params}
}

// Detail codes an error that comes from elsewhere (Kubernetes, a mail server, a
// parser). Its text, which nobody can translate, is the "detail" param; the
// message is that text after prefix, or alone if prefix is empty.
func Detail(code, prefix string, err error) *Error {
	msg := err.Error()
	if prefix != "" {
		msg = prefix + ": " + msg
	}
	return &Error{Code: code, Message: msg, Params: Params{"detail": err.Error()}}
}
