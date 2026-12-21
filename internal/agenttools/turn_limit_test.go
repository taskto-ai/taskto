package agenttools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/instancelimits"
)

func TestAFullInstanceReachesAToolCallerAsACodedTooManyRequests(t *testing.T) {
	full := fmt.Errorf("opening the child: %w", &instancelimits.FullError{Resource: instancelimits.Turns, Limit: 4})
	err := (&Service{}).refusal(context.Background(), "open_child", full)
	refusedCoded(t, err, http.StatusTooManyRequests, apierr.CodeInstanceTurnsBusy)
	var refused *Refusal
	if !errors.As(err, &refused) || refused.Params["max"] != 4 {
		t.Fatalf("refusal = %+v", refused)
	}
}
