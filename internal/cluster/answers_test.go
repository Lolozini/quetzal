package cluster

import (
	"context"
	"errors"
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestARefusalIsAnAnswer(t *testing.T) {
	refused := apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "", errors.New("no"))
	for err, want := range map[error]bool{
		refused:                                    true,
		fmt.Errorf("probe: %w", refused):           true,
		context.DeadlineExceeded:                   false,
		errors.New("dial tcp: connection refused"): false,
	} {
		if got := Answered(err); got != want {
			t.Errorf("Answered(%v) = %v, want %v", err, got, want)
		}
	}
	if !Answered(nil) {
		t.Error("no error is not an answer")
	}
}
