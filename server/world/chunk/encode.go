package chunk

import (
	"bytes"
	"sync"
)

const (
	// SubChunkVersion is the current version of the written sub chunks, specifying the format they are
	// written on disk and over network.
	SubChunkVersion = 9
	// CurrentBlockVersion is the current version of blocks (states) of the game. This version is composed
	// of 4 bytes indicating a version, interpreted as a big endian int. The current version represents
	// 1.21.60.33 {1, 21, 60, 33}.
	CurrentBlockVersion int32 = 18168865
)

type encodeScratch struct {
	buf     *bytes.Buffer
	scratch []byte
}

var (
	// pool is used to pool byte buffers and encode scratch slices used for encoding chunks.
	pool = sync.Pool{
		New: func() any {
			return &encodeScratch{
				buf:     bytes.NewBuffer(make([]byte, 0, 1024)),
				scratch: make([]byte, 0, 1024),
			}
		},
	}
)

type (
	// SerialisedData holds the serialised data of a chunk. It consists of the chunk's block data itself, a height
	// map, the biomes and entities and block entities.
	SerialisedData struct {
		// sub holds the data of the serialised sub chunks in a chunk. Sub chunks that are empty or that otherwise
		// don't exist are represented as an empty slice (or technically, nil).
		SubChunks [][]byte
		// Biomes is the biome data of the chunk, which is composed of a biome storage for each sub-chunk.
		Biomes []byte
	}
	// blockEntry represents a block as found in a disk save of a world.
	blockEntry struct {
		Name    string         `nbt:"name"`
		State   map[string]any `nbt:"states"`
		Version int32          `nbt:"version"`
	}
)

// Encode encodes Chunk to an intermediate representation SerialisedData. An Encoding may be passed to encode either for
// network or disk purposed, the most notable difference being that the network encoding generally uses varints and no
// NBT.
func Encode(c *Chunk, e Encoding) SerialisedData {
	d := SerialisedData{SubChunks: make([][]byte, len(c.sub))}
	for i := range c.sub {
		d.SubChunks[i] = EncodeSubChunk(c, e, i)
	}
	d.Biomes = EncodeBiomes(c, e)
	return d
}

// EncodeSubChunk encodes a sub-chunk from a chunk into bytes. An Encoding may be passed to encode either for network or
// disk purposed, the most notable difference being that the network encoding generally uses varints and no NBT.
func EncodeSubChunk(c *Chunk, e Encoding, ind int) []byte {
	es := pool.Get().(*encodeScratch)
	buf := es.buf
	defer func() {
		buf.Reset()
		pool.Put(es)
	}()

	s := c.sub[ind]
	_ = buf.WriteByte(SubChunkVersion)
	_ = buf.WriteByte(byte(len(s.storages)))
	_ = buf.WriteByte(uint8(ind + (c.r[0] >> 4)))
	for _, storage := range s.storages {
		es.scratch = encodePalettedStorage(buf, storage, nil, e, BlockPaletteEncoding{Blocks: c.br}, es.scratch)
	}
	sub := make([]byte, buf.Len())
	copy(sub, buf.Bytes())
	return sub
}

// EncodeBiomes encodes the biomes of a chunk into bytes. An Encoding may be passed to encode either for network or
// disk purposed, the most notable difference being that the network encoding generally uses varints and no NBT.
func EncodeBiomes(c *Chunk, e Encoding) []byte {
	es := pool.Get().(*encodeScratch)
	buf := es.buf
	defer func() {
		buf.Reset()
		pool.Put(es)
	}()

	var previous *PalettedStorage
	for _, b := range c.biomes {
		es.scratch = encodePalettedStorage(buf, b, previous, e, BiomePaletteEncoding, es.scratch)
		previous = b
	}
	biomes := make([]byte, buf.Len())
	copy(biomes, buf.Bytes())
	return biomes
}

// encodePalettedStorage encodes a PalettedStorage into a bytes.Buffer. The Encoding passed is used to write the Palette
// of the PalettedStorage.
func encodePalettedStorage(buf *bytes.Buffer, storage, previous *PalettedStorage, e Encoding, pe paletteEncoding, scratch []byte) []byte {
	if storage.Equal(previous) {
		_ = buf.WriteByte(0x7f<<1 | e.network())
		return scratch
	}
	need := len(storage.indices)*4 + 1
	if cap(scratch) < need {
		scratch = make([]byte, need)
	} else {
		scratch = scratch[:need]
	}
	scratch[0] = byte(storage.bitsPerIndex<<1) | e.network()

	for i, v := range storage.indices {
		// Explicitly don't use the binary package to greatly improve performance of writing the uint32s.
		base := i*4 + 1
		scratch[base], scratch[base+1], scratch[base+2], scratch[base+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
	}
	_, _ = buf.Write(scratch)

	e.encodePalette(buf, storage.palette, pe)
	return scratch
}
