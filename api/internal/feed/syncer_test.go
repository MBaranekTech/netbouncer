package feed

import (
	"errors"
	"testing"
	"time"
)

func TestThrottle(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }

	tests := []struct {
		name                    string
		lastAttempt, lastSucces *time.Time
		wantErr                 bool
	}{
		{"never synced", nil, nil, false},
		{"just succeeded", at(time.Second), at(time.Second), true},
		{"succeeded within window", at(4 * time.Minute), at(4 * time.Minute), true},
		{"succeeded long ago", at(10 * time.Minute), at(10 * time.Minute), false},
		// A failed attempt must not lock the endpoint for minutes: the k8s Job
		// retries on backoff and operators retry after fixing the cause.
		{"failed a minute ago", at(time.Minute), nil, false},
		{"failed just now", at(5 * time.Second), nil, true},
		// Old success, fresh failure: retry window governs.
		{"old success, fresh failure", at(2 * time.Second), at(time.Hour), true},
		{"old success, failure past retry window", at(45 * time.Second), at(time.Hour), false},
	}
	for _, tt := range tests {
		err := throttle(tt.lastAttempt, tt.lastSucces, now)
		if (err != nil) != tt.wantErr {
			t.Errorf("%s: throttle err = %v, wantErr %v", tt.name, err, tt.wantErr)
			continue
		}
		if err != nil && !errors.Is(err, ErrTooSoon) {
			t.Errorf("%s: error should wrap ErrTooSoon, got %v", tt.name, err)
		}
	}
}
