package testskip

import (
	"context"
	"testing"
	"time"

	"example.com/kk/internal/core"
)

func TestRegister(t *testing.T) {
	core.On(&core.Subscriptions{}, nil, func(ctx context.Context, e struct{}) error {
		time.Sleep(time.Millisecond)
		return nil
	})
}
