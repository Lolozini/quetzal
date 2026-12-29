package api

import (
	"errors"
	"log"
	"maps"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/store"
)

// Every error the API answers is a JSON object:
//
//	{"error": "<an English sentence>", "code": "<a stable code>", "params": {…}}
//
// "error" is what it always was. "code" is what a program should compare:
// openapi.yaml lists them, and TestErrorCodes holds that list, this package and
// the panel's translations together. "params", when there is any, holds the
// values the sentence was built with.

// statusCodes are the codes of the errors that have none of their own: those a
// client can do nothing more precise about than their status says.
var statusCodes = map[int]string{
	http.StatusBadRequest:            "invalid_request",
	http.StatusUnauthorized:          "unauthorized",
	http.StatusForbidden:             "forbidden",
	http.StatusNotFound:              "not_found",
	http.StatusMethodNotAllowed:      "method_not_allowed",
	http.StatusConflict:              "conflict",
	http.StatusRequestEntityTooLarge: "too_large",
	http.StatusBadGateway:            "upstream_failed",
	http.StatusServiceUnavailable:    "unavailable",
}

// internalCode is the panel's own failures, and any status statusCodes lacks.
const internalCode = "internal"

// sentinelCodes are the codes of the errors other packages compare by identity.
var sentinelCodes = []struct {
	err  error
	code string
}{
	{store.ErrConfirmationInvalid, "confirmation_invalid"},
	{store.ErrDatabaseHostFull, "database_host_full"},
	{store.ErrDatabaseHostNamespaceInUse, "database_host_namespace_taken"},
	{store.ErrDatabaseRotationActive, "database_rotation_active"},
	{store.ErrDatabaseRotationRemote, "database_rotation_failed"},
	{store.ErrNoFreeNodePort, "node_ports_exhausted"},
	{store.ErrNodePortTaken, "node_port_taken"},
	{store.ErrScheduleActive, "schedule_active"},
	{store.ErrTooManyChannels, "channel_limit_reached"},
	{store.ErrTooManyBackupsPending, "pending_backup_limit_reached"},
	{store.ErrTooManyDatabases, "database_limit_reached"},
	{store.ErrTooManySchedules, "schedule_limit_reached"},
	{store.ErrTransferActive, "transfer_active"},
	{store.ErrSourceCopyLeft, "transfer_copy_left"},
	{store.ErrTransferChanged, "transfer_changed"},
	{store.ErrTransferOperationActive, "backup_running"},
}

// codeOf is the code and params of an error answered with status.
func codeOf(status int, err error) (string, apierr.Params) {
	var coded *apierr.Error
	if errors.As(err, &coded) {
		return coded.Code, coded.Params
	}
	for _, s := range sentinelCodes {
		if errors.Is(err, s.err) {
			return s.code, nil
		}
	}
	if code, ok := statusCodes[status]; ok {
		return code, nil
	}
	return internalCode, nil
}

// writeError answers an error that has no code of its own; the status gives it
// one. A refusal a user can act on should have its own: writeCode or writeErr.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeErr(w, status, errors.New(msg))
}

// writeCode answers an error that always reads the same.
func writeCode(w http.ResponseWriter, status int, code, msg string) {
	writeErr(w, status, apierr.New(code, msg))
}

// writeMissing answers a lookup that gave nothing to work on: what was asked for
// is said not to exist only when the database says so. One that did not answer
// is a failure of the panel's.
func writeMissing(w http.ResponseWriter, err error, code, msg string) {
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCode(w, http.StatusNotFound, code, msg)
}

// unlessFailed is refusal, for a request that names something the database does
// not have, or the failure of the lookup itself.
func unlessFailed(err, refusal error) error {
	if errors.Is(err, store.ErrNotFound) {
		return refusal
	}
	return err
}

// writeRequestError answers what kept a request from being understood: 400 for a
// refusal, which has a code of its own, 500 for a failure of the panel's.
func writeRequestError(w http.ResponseWriter, err error) {
	var refusal *apierr.Error
	if errors.As(err, &refusal) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// writeErr answers err, with the code it carries.
func writeErr(w http.ResponseWriter, status int, err error) {
	writeErrWith(w, status, err, nil)
}

// writeErrWith answers err with more members beside it, for the errors that
// tell what is in the way.
func writeErrWith(w http.ResponseWriter, status int, err error, extra map[string]any) {
	// A failure of the panel's own (a database error, say) was answered and
	// forgotten, so the log had nothing to show for it. A 503 is left out: it
	// answers states the UI polls through, a stopped server's stats for one.
	if status == http.StatusInternalServerError {
		log.Printf("answered %d: %s", status, err)
	}
	code, params := codeOf(status, err)
	msg := err.Error()
	if status == http.StatusInternalServerError && code == internalCode {
		// It speaks of what is behind the panel: a database's address and
		// account, a cluster's. The log above has it.
		msg = "internal error; the panel's log says more"
	}
	body := map[string]any{}
	maps.Copy(body, extra)
	body["error"], body["code"] = msg, code
	if len(params) > 0 {
		body["params"] = params
	}
	writeJSON(w, status, body)
}

// kubeError codes a request to a server's cluster that failed, as the server's
// users read it. What the cluster's API answered is about the server; any other
// error names the cluster's address, and is left to the log.
func kubeError(code, what string, err error) error {
	var status apierrors.APIStatus
	if errors.As(err, &status) && status.Status().Message != "" {
		return apierr.Detail(code, what, errors.New(status.Status().Message))
	}
	log.Printf("%s: %v", what, err)
	return apierr.New(code, what)
}
