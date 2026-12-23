package main

import (
	"errors"
	"testing"
	"time"
)

func TestWaitForTransports(t *testing.T) {
	t.Run("one that ends leaves the others running", func(t *testing.T) {
		errCh := make(chan error, 2)
		errCh <- nil // stdin was closed
		done := make(chan error, 1)
		go func() { done <- waitForTransports(errCh, 2) }()

		select {
		case <-done:
			t.Fatal("returned while a transport was still running")
		case <-time.After(100 * time.Millisecond):
		}
		errCh <- nil
		if err := <-done; err != nil {
			t.Errorf("err = %v, want nil", err)
		}
	})
	t.Run("a failure ends the wait at once", func(t *testing.T) {
		errCh := make(chan error, 2)
		want := errors.New("port in use")
		errCh <- want
		if err := waitForTransports(errCh, 2); !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
	})
}
