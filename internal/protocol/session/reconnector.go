package session

import (
	"context"
	"time"
)

const (
	DefaultReconnectInterval  = 5 * time.Second
	DefaultReconnectMaxWindow = 65 * time.Second
	MaxRetriesBluetooth       = 6
	MaxRetriesWiFi            = 12
)

// ReconnectOptions configures NotificationConnectionReconnector behavior.
type ReconnectOptions struct {
	IsBluetooth    bool
	RetryInterval  time.Duration // default 5s
	MaxWindow      time.Duration // default 65s
	MaxAttempts    int           // default 6 (BT) or 12 (Wi-Fi)
	AttemptConnect func(ctx context.Context, attempt int) error
	OnStatusChange func(reconnecting bool)
}

// RunReconnector retries establishing the session according to Samsung Flow's 5s interval / 65s maximum window rules.
func RunReconnector(ctx context.Context, opts ReconnectOptions) error {
	interval := opts.RetryInterval
	if interval <= 0 {
		interval = DefaultReconnectInterval
	}
	maxWindow := opts.MaxWindow
	if maxWindow <= 0 {
		maxWindow = DefaultReconnectMaxWindow
	}
	maxAttempts := opts.MaxAttempts
	if maxAttempts <= 0 {
		if opts.IsBluetooth {
			maxAttempts = MaxRetriesBluetooth
		} else {
			maxAttempts = MaxRetriesWiFi
		}
	}

	if opts.OnStatusChange != nil {
		opts.OnStatusChange(true)
		defer opts.OnStatusChange(false)
	}

	windowCtx, cancel := context.WithTimeout(ctx, maxWindow)
	defer cancel()

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if windowCtx.Err() != nil {
			if lastErr != nil {
				return lastErr
			}
			return windowCtx.Err()
		}
		err := opts.AttemptConnect(windowCtx, attempt)
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt == maxAttempts {
			break
		}
		timer := time.NewTimer(interval)
		select {
		case <-windowCtx.Done():
			timer.Stop()
			return lastErr
		case <-timer.C:
		}
	}
	return lastErr
}
