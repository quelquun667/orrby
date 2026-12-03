package preview

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"sync"
	"testing"
	"time"
)

// Decodings that never end hold their place (a decoder of the Budget): with
// all the places taken, one more image waits, and it goes through as soon as
// one decoding ends.
func TestDecoderPlacesAreHeldUntilTheDecodingEnds(t *testing.T) {
	const places = 3
	var mu sync.Mutex
	var releases []chan struct{}
	started := make(chan struct{}, 16)
	old := decode
	decode = func(r io.Reader) (image.Image, error) {
		mu.Lock()
		mine := make(chan struct{})
		releases = append(releases, mine)
		mu.Unlock()
		started <- struct{}{}
		<-mine
		return nil, errors.New("test: stopped")
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range releases {
			select {
			case <-c:
			default:
				close(c)
			}
		}
		decode = old
	})
	data := pngFile(t, 20, 20, 0xff)
	lim := DefaultLimits
	lim.Timeout = 20 * time.Millisecond
	b := NewBudget(64<<20, places)
	for range places {
		if _, err := MakeWith(t.Context(), bytes.NewReader(data), PNG, lim, b); !errors.Is(err, ErrTimeout) {
			t.Fatalf("error = %v, want ErrTimeout", err)
		}
		<-started
	}
	// One more: it waits for a place, whatever the memory left.
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := MakeWith(ctx, bytes.NewReader(data), PNG, lim, b); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("with every place taken: error = %v, want to wait", err)
	}
	select {
	case <-started:
		t.Fatal("a decoding started beyond the places")
	default:
	}
	// The same image, waiting, goes through once a decoding ends.
	result := make(chan error, 1)
	go func() {
		_, err := MakeWith(t.Context(), bytes.NewReader(data), PNG, lim, b)
		result <- err
	}()
	select {
	case err := <-result:
		t.Fatalf("returned with every place taken: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	mu.Lock()
	close(releases[0])
	mu.Unlock()
	select {
	case err := <-result:
		if !errors.Is(err, ErrTimeout) { // it started (and was given up on), so it had a place
			t.Fatalf("after a place was freed: error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a freed place was not given to the waiting image")
	}
}
