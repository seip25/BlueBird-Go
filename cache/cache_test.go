package cache

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCache(t *testing.T) {
	c := New[string, int](Options{TTL: 50 * time.Millisecond})
	defer c.Close()
	c.Set("a", 1, 0)
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatal("get")
	}
	time.Sleep(70 * time.Millisecond)
	if _, ok := c.Get("a"); ok {
		t.Fatal("expired value returned")
	}
	var calls int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, _ := c.Remember("k", time.Second, func() (int, error) {
				atomic.AddInt32(&calls, 1)
				time.Sleep(20 * time.Millisecond)
				return 7, nil
			})
			if v != 7 {
				t.Error("remember value")
			}
		}()
	}
	wg.Wait()
	if calls != 1 {
		t.Fatalf("Remember ran %d times", calls)
	}
}
