package chunk

import (
	"bytes"
	"math"
	"sync"

	"github.com/df-mc/dragonfly/server/block/cube"
)

// lightArea represents a square area of N*N chunks. It is used for light calculation specifically.
type lightArea struct {
	br           BlockRegistry
	baseX, baseZ int
	c            []*Chunk
	w            int
	r            cube.Range
}

// lightQueue is a FIFO ring buffer used during light propagation.
type lightQueue struct {
	nodes []lightNode
	head  int
	tail  int
	size  int
}

// initialLightQueueCapacity is the starting size for pooled light propagation queues.
// lightNode is 8 bytes (a packed uint64 with no pointers), so 1024 entries occupy 8 KiB.
const (
	initialLightQueueCapacity = 1024
	maxPooledLightQueueCap    = 16384
)

var lightQueuePool = sync.Pool{
	New: func() any {
		return &lightQueue{nodes: make([]lightNode, initialLightQueueCapacity)}
	},
}

func getLightQueue() *lightQueue {
	q := lightQueuePool.Get().(*lightQueue)
	q.head, q.tail, q.size = 0, 0, 0
	return q
}

func putLightQueue(q *lightQueue) {
	if q == nil || cap(q.nodes) > maxPooledLightQueueCap {
		return
	}
	lightQueuePool.Put(q)
}

// push appends a node to the tail, growing storage if full.
func (q *lightQueue) push(n lightNode) {
	if q.size == len(q.nodes) {
		q.grow()
	}
	q.nodes[q.tail] = n
	q.tail++
	if q.tail == len(q.nodes) {
		q.tail = 0
	}
	q.size++
}

// pop removes and returns the oldest queued node.
func (q *lightQueue) pop() (lightNode, bool) {
	if q.size == 0 {
		return 0, false
	}
	n := q.nodes[q.head]
	q.head++
	if q.head == len(q.nodes) {
		q.head = 0
	}
	q.size--
	return n, true
}

// grow expands the ring buffer and reorders elements to start at index 0.
func (q *lightQueue) grow() {
	nodes := make([]lightNode, len(q.nodes)<<1)
	if q.head < q.tail {
		copy(nodes, q.nodes[q.head:q.tail])
	} else {
		n := copy(nodes, q.nodes[q.head:])
		copy(nodes[n:], q.nodes[:q.tail])
	}
	q.head = 0
	q.tail = q.size
	q.nodes = nodes
}

// LightArea creates a lightArea with the lower corner of the lightArea at baseX and baseZ. The length of the Chunk
// slice must be a square of a number, so 1, 4, 9 etc.
func LightArea(c []*Chunk, baseX, baseZ int) *lightArea {
	w := int(math.Sqrt(float64(len(c))))
	if len(c) != w*w {
		panic("area must have a square chunk area")
	}
	return &lightArea{
		br:    c[0].br,
		c:     c,
		w:     w,
		baseX: baseX << 4,
		baseZ: baseZ << 4,
		r:     c[0].r,
	}
}

// Fill executes the light 'filling' stage, where the lightArea is filled with light coming only from the
// individual chunks within the lightArea itself, without light crossing chunk borders.
func (a *lightArea) Fill() {
	a.initialiseLightSlices()
	queue := getLightQueue()
	defer putLightQueue(queue)

	a.insertBlockLightNodes(queue)
	a.insertSkyLightNodes(queue)

	a.drain(queue)
}

// Spread executes the light 'spreading' stage, where the lightArea has light spread from every Chunk into the
// neighbouring chunks. The neighbouring chunks must have passed the light 'filling' stage before this
// function is called for an lightArea that includes them.
func (a *lightArea) Spread() {
	queue := getLightQueue()
	defer putLightQueue(queue)

	a.insertLightSpreadingNodes(queue, false)
	a.insertLightSpreadingNodes(queue, true)

	a.drain(queue)
}

func (a *lightArea) lightFilterSub(sub *SubChunk, ux, uy, uz uint8) uint8 {
	storages := sub.storages
	switch len(storages) {
	case 0:
		return 0
	case 1:
		return a.br.FilteringBlock(storages[0].At(ux, uy, uz))
	default:
		level := a.br.FilteringBlock(storages[0].At(ux, uy, uz))
		if v := a.br.FilteringBlock(storages[1].At(ux, uy, uz)); v > level {
			return v
		}
		return level
	}
}

func (a *lightArea) lightEmitSub(sub *SubChunk, ux, uy, uz uint8) uint8 {
	storages := sub.storages
	switch len(storages) {
	case 0:
		return 0
	case 1:
		return a.br.LightBlock(storages[0].At(ux, uy, uz))
	default:
		level := a.br.LightBlock(storages[0].At(ux, uy, uz))
		if v := a.br.LightBlock(storages[1].At(ux, uy, uz)); v > level {
			return v
		}
		return level
	}
}

var (
	fullLight    = bytes.Repeat([]byte{0xff}, 2048)
	fullLightPtr = &fullLight[0]
	noLight      = make([]uint8, 2048)
	noLightPtr   = &noLight[0]
)

// initialiseLightSlices initialises all light slices in the sub chunks of all chunks either with full light if there is
// no sub chunk with any blocks above it, or with empty light if there is. The sub chunks with empty light are then
// ready to be properly calculated.
func (a *lightArea) initialiseLightSlices() {
	for _, c := range a.c {
		index := len(c.sub) - 1
		for index >= 0 {
			sub := c.sub[index]
			if !sub.Empty() {
				// We've hit the topmost empty SubChunk.
				break
			}
			sub.skyLight = fullLight
			sub.blockLight = noLight
			index--
		}
		for index >= 0 {
			// Fill up the rest of the sub chunks with empty light. We will do light calculation for these sub chunks
			// later on.
			c.sub[index].skyLight = noLight
			c.sub[index].blockLight = noLight
			index--
		}
	}
}
