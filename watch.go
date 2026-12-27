package trilark

import (
	"context"
	"errors"
	"io/fs"
	"time"
)

// Watch refreshes immediately, then waits interval after each pass. It retries
// failed passes and reports them through notify, called synchronously outside
// locks. A nil notify makes the first refresh error terminal. Close stops Watch.
// A replaced root always ends the watch with ErrRootChanged.
func (x *Index) Watch(ctx context.Context, interval time.Duration, notify func(Coverage, error)) error {
	if interval < 100*time.Millisecond {
		return errors.New("watch interval must be at least 100ms")
	}
	for {
		c, err := x.Refresh(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, fs.ErrClosed) || errors.Is(err, ErrRootChanged) {
			return err
		}
		if notify != nil {
			notify(c, err)
		} else if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-x.done:
			return fs.ErrClosed
		case <-time.After(interval):
		}
	}
}
