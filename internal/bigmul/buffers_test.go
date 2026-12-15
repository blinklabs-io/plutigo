// Copyright 2026 Blink Labs Software
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package bigmul

import (
	"runtime"
	"sync"
	"testing"
)

func TestBufferCacheReusesAndFitsClosest(t *testing.T) {
	t.Parallel()
	var c bufferCache
	small, middle, large := make([]uint64, 100), make([]uint64, 200), make([]uint64, 300)
	c.put(large)
	c.put(small)
	c.put(middle)

	got := c.get(150)
	if len(got) != 150 || &got[0] != &middle[0] {
		t.Fatalf("get(150) did not return the 200-word buffer: len %d", len(got))
	}
	if got := c.get(50); &got[0] != &small[0] {
		t.Fatalf("get(50) did not return the 100-word buffer")
	}
	if got := c.get(301); &got[0] == &large[0] || len(got) != 301 {
		t.Fatalf("get(301) returned a buffer too short for it")
	}
	if got := c.get(300); &got[0] != &large[0] {
		t.Fatalf("get(300) did not return the 300-word buffer")
	}
	if c.held != 0 || len(c.free) != 0 {
		t.Fatalf("cache still holds %d words in %d buffers", c.held, len(c.free))
	}
}

func TestBufferCacheIsBoundedAndReleases(t *testing.T) {
	t.Parallel()
	var c bufferCache
	third := cacheMaxWords/3 + 1
	first, second := make([]uint64, third), make([]uint64, third)
	c.put(first)
	c.put(second)
	c.put(make([]uint64, third))
	if c.held > cacheMaxWords || len(c.free) != 2 {
		t.Fatalf("cache holds %d words in %d buffers, want at most %d words in 2", c.held, len(c.free), cacheMaxWords)
	}
	c.put(make([]uint64, cacheMaxWords+1))
	if c.held > cacheMaxWords || len(c.free) != 2 {
		t.Fatalf("cache kept a buffer larger than its bound")
	}

	c.expire(c.gen)
	if c.held != 0 || len(c.free) != 0 {
		t.Fatalf("expire left %d words in %d buffers", c.held, len(c.free))
	}
	if got := c.get(third); &got[0] == &first[0] || &got[0] == &second[0] {
		t.Fatalf("get returned a buffer released earlier")
	}
}

// An expiry whose timer fired before a later put, but which took the lock
// only after that put, must keep what the put returned.
func TestBufferCacheStaleExpiryKeepsLaterPut(t *testing.T) {
	t.Parallel()
	var c bufferCache
	c.put(make([]uint64, 100))
	stale := c.gen
	later := make([]uint64, 200)
	c.put(later)
	c.expire(stale)
	if got := c.get(200); &got[0] != &later[0] {
		t.Fatal("a stale expiry dropped the buffer of a later put")
	}
	c.expire(c.gen)
	if c.held != 0 || len(c.free) != 0 {
		t.Fatalf("a current expiry left %d words in %d buffers", c.held, len(c.free))
	}
}

// A buffer must belong to one caller at a time: with the cache shared by
// goroutines, two that held the same array would overwrite each other.
func TestBufferCacheNeverSharesABuffer(t *testing.T) {
	t.Parallel()
	var c bufferCache
	var wg sync.WaitGroup
	failures := make(chan string, 8)
	for id := range 8 {
		wg.Go(func() {
			for round := range 2000 {
				b := c.get(64 + round%3)
				mark := uint64(id)<<32 | uint64(round)
				for i := range b {
					b[i] = mark
				}
				runtime.Gosched()
				for i := range b {
					if b[i] != mark {
						failures <- "a buffer was handed to two goroutines at once"
						return
					}
				}
				c.put(b)
			}
		})
	}
	wg.Wait()
	close(failures)
	for msg := range failures {
		t.Fatal(msg)
	}
}
