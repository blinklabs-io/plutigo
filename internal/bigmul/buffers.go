// Copyright 2026 Blink Labs Software
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package bigmul

import (
	"slices"
	"sync"
	"time"
)

// bufferCache keeps the work arrays of finished products for the next one.
// A transform array is megabytes, and the runtime hands freed memory of that
// size back to the operating system between collections, so allocating one
// per product spends more time in page faults than a small transform spends
// computing. A sync.Pool does not help: an item it holds survives at most two
// collections, and a script that multiplies large integers collects often.
//
// What the cache holds is bounded in size, and it lets go of everything after
// idleAfter without a product, so an idle process holds nothing.
type bufferCache struct {
	mu    sync.Mutex
	free  [][]uint64
	held  int // words in free
	timer *time.Timer
	// gen counts puts. An expiry carries the gen of the put that armed it
	// and does nothing once another put has followed: a timer that already
	// fired can run its callback after a later put, and that callback must
	// not drop the buffers the put just returned.
	gen uint64
}

const (
	// cacheMaxWords bounds the words the cache keeps: 16 MiB.
	cacheMaxWords = 2 << 20
	// idleAfter is how long the cache keeps buffers after the last product.
	idleAfter = 5 * time.Second
)

// buffers is the cache every product uses.
var buffers bufferCache

// get returns n words that may hold anything, from the smallest cached
// buffer that is long enough or else newly allocated.
func (c *bufferCache) get(n int) []uint64 {
	c.mu.Lock()
	best := -1
	for i, b := range c.free {
		if cap(b) >= n && (best < 0 || cap(b) < cap(c.free[best])) {
			best = i
		}
	}
	if best >= 0 {
		b := c.free[best]
		// slices.Delete clears the vacated slot, so the cache keeps no
		// reference to a buffer it has handed out.
		c.free = slices.Delete(c.free, best, best+1)
		c.held -= cap(b)
		c.mu.Unlock()
		return b[:n]
	}
	c.mu.Unlock()
	return make([]uint64, n)
}

// put hands a buffer back. Buffers that would take the cache past its bound
// are left to the collector.
func (c *bufferCache) put(b []uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held+cap(b) > cacheMaxWords {
		return
	}
	c.free = append(c.free, b[:cap(b)])
	c.held += cap(b)
	c.gen++
	gen := c.gen
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(idleAfter, func() { c.expire(gen) })
}

// expire drops every cached buffer unless a put has followed the one with
// generation gen.
func (c *bufferCache) expire(gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return
	}
	c.free = nil
	c.held = 0
}
