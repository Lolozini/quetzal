package cluster

import (
	"errors"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// Answered reports whether err, from a call to a cluster, is that cluster's own
// answer: a refusal says it is there, where a timeout or a refused connection
// says it is not. A nil error is an answer too.
func Answered(err error) bool {
	var status apierrors.APIStatus
	return err == nil || errors.As(err, &status)
}
