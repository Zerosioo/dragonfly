package session

import (
	"bytes"

	"github.com/cespare/xxhash/v2"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// subChunkRequests is set to true to enable the sub-chunk request system. This can (likely) cause unexpected issues,
// but also solves issues with block entities such as item frames and lecterns as of v1.19.10.
const subChunkRequests = true

// ViewChunk ...
func (s *Session) ViewChunk(pos world.ChunkPos, dim world.Dimension, blockEntities map[cube.Pos]world.Block, c *chunk.Chunk) {
	if !s.conn.ClientCacheEnabled() {
		s.sendNetworkChunk(pos, dim, c, blockEntities)
		return
	}
	s.sendBlobHashes(pos, dim, c, blockEntities)
}

// ViewSubChunks ...
func (s *Session) ViewSubChunks(centre world.SubChunkPos, offsets []protocol.SubChunkOffset, tx *world.Tx) {
	r := tx.Range()
	cacheEnabled := s.conn.ClientCacheEnabled()

	entries := make([]protocol.SubChunkEntry, 0, len(offsets))
	var transaction map[uint64]struct{}
	if cacheEnabled {
		transaction = make(map[uint64]struct{})
	}
	var (
		lastPos world.ChunkPos
		lastCol *world.Column
		lastHM  chunk.HeightMap
		hasLast bool
	)
	for _, offset := range offsets {
		ind := int16(centre.Y()) + int16(offset[1]) - int16(r[0])>>4
		if ind < 0 || ind > int16(r.Height()>>4) {
			entries = append(entries, protocol.SubChunkEntry{Result: protocol.SubChunkResultIndexOutOfBounds, Offset: offset})
			continue
		}
		pos := world.ChunkPos{
			centre.X() + int32(offset[0]),
			centre.Z() + int32(offset[2]),
		}
		if !hasLast || pos != lastPos {
			col, ok := s.chunkLoader.Chunk(pos)
			if !ok {
				entries = append(entries, protocol.SubChunkEntry{Result: protocol.SubChunkResultChunkNotFound, Offset: offset})
				continue
			}
			lastPos, lastCol, lastHM, hasLast = pos, col, col.HeightMap(), true
		}
		entries = append(entries, s.subChunkEntry(offset, ind, lastCol, lastHM, cacheEnabled, transaction))
	}
	if cacheEnabled && len(transaction) > 0 {
		s.blobMu.Lock()
		s.openChunkTransactions = append(s.openChunkTransactions, transaction)
		s.blobMu.Unlock()
	}
	dim, _ := world.DimensionID(tx.World().Dimension())
	s.writePacket(&packet.SubChunk{
		Dimension:       int32(dim),
		Position:        protocol.SubChunkPos(centre),
		CacheEnabled:    cacheEnabled,
		SubChunkEntries: entries,
	})
}

func (s *Session) subChunkEntry(offset protocol.SubChunkOffset, ind int16, col *world.Column, chunkMap chunk.HeightMap, cacheEnabled bool, transaction map[uint64]struct{}) protocol.SubChunkEntry {
	subMapType, subMap := byte(protocol.HeightMapDataHasData), protocol.HeightMap{}
	subY := col.SubY(ind)
	higher, lower := true, true
	for z := uint8(0); z < 16; z++ {
		for x := uint8(0); x < 16; x++ {
			y := chunkMap.At(x, z)
			otherInd := col.SubIndex(y)
			switch {
			case otherInd > ind:
				subMap[z][x], lower = 16, false
			case otherInd < ind:
				subMap[z][x], higher = -1, false
			default:
				subMap[z][x], lower, higher = int8(y-subY), false, false
			}
		}
	}
	var subMapData protocol.Optional[protocol.HeightMap]
	switch {
	case higher:
		subMapType = protocol.HeightMapDataTooHigh
	case lower:
		subMapType = protocol.HeightMapDataTooLow
	default:
		subMapData = protocol.Option(subMap)
	}

	sub := col.Sub()[ind]
	if sub.Empty() {
		return protocol.SubChunkEntry{
			Result:              protocol.SubChunkResultSuccessAllAir,
			HeightMapType:       subMapType,
			HeightMapData:       subMapData,
			RenderHeightMapType: subMapType,
			RenderHeightMapData: subMapData,
			Offset:              offset,
		}
	}

	serialisedSubChunk := chunk.EncodeSubChunk(col.Chunk, chunk.NetworkEncoding, int(ind))

	var beBytes []byte
	if len(col.BlockEntities) > 0 {
		var blockEntityBuf *bytes.Buffer
		var enc *nbt.Encoder
		for pos, b := range col.BlockEntities {
			if n, ok := b.(world.NBTer); ok && col.SubIndex(int16(pos.Y())) == ind {
				if blockEntityBuf == nil {
					blockEntityBuf = bytes.NewBuffer(nil)
					enc = nbt.NewEncoderWithEncoding(blockEntityBuf, nbt.NetworkLittleEndian)
				}
				d := n.EncodeNBT()
				d["x"], d["y"], d["z"] = int32(pos[0]), int32(pos[1]), int32(pos[2])
				_ = enc.Encode(d)
			}
		}
		if blockEntityBuf != nil {
			beBytes = blockEntityBuf.Bytes()
		}
	}

	if cacheEnabled {
		if hash := xxhash.Sum64(serialisedSubChunk); s.trackBlob(hash, serialisedSubChunk) {
			transaction[hash] = struct{}{}
			return protocol.SubChunkEntry{
				Result:              protocol.SubChunkResultSuccess,
				BlobHash:            protocol.Option(hash),
				RawPayload:          protocol.Option(beBytes),
				HeightMapType:       subMapType,
				HeightMapData:       subMapData,
				RenderHeightMapType: subMapType,
				RenderHeightMapData: subMapData,
				Offset:              offset,
			}
		}
	}
	payload := serialisedSubChunk
	if len(beBytes) > 0 {
		payload = append(serialisedSubChunk, beBytes...)
	}
	return protocol.SubChunkEntry{
		Result:              protocol.SubChunkResultSuccess,
		RawPayload:          protocol.Option(payload),
		HeightMapType:       subMapType,
		HeightMapData:       subMapData,
		RenderHeightMapType: subMapType,
		RenderHeightMapData: subMapData,
		Offset:              offset,
	}
}

// dimensionID returns the dimension ID of the world that the session is in.
func (s *Session) dimensionID(dim world.Dimension) int32 {
	d, _ := world.DimensionID(dim)
	return int32(d)
}

// sendBlobHashes sends chunk blob hashes of the data of the chunk and stores the data in a map of blobs. Only
// data that the client doesn't yet have will be sent over the network.
func (s *Session) sendBlobHashes(pos world.ChunkPos, dim world.Dimension, c *chunk.Chunk, blockEntities map[cube.Pos]world.Block) {
	if subChunkRequests {
		biomes := chunk.EncodeBiomes(c, chunk.NetworkEncoding)
		if hash := xxhash.Sum64(biomes); s.trackBlob(hash, biomes) {
			s.writePacket(&packet.LevelChunk{
				Dimension:     s.dimensionID(dim),
				SubChunkCount: 0,
				Position:      protocol.ChunkPos(pos),
				SubChunkLimit: protocol.Option(int32(c.HighestFilledSubChunk())),
				BlobHashes:    []uint64{hash},
				RawPayload:    []byte{0},
				CacheEnabled:  true,
			})
			return
		}
	}

	var (
		data   = chunk.Encode(c, chunk.NetworkEncoding)
		count  = uint32(len(data.SubChunks))
		blobs  = append(data.SubChunks, data.Biomes)
		hashes = make([]uint64, len(blobs))
		m      = make(map[uint64]struct{}, len(blobs))
	)
	for i, blob := range blobs {
		h := xxhash.Sum64(blob)
		hashes[i], m[h] = h, struct{}{}
	}

	s.blobMu.Lock()
	s.openChunkTransactions = append(s.openChunkTransactions, m)
	if len(s.blobs) > 4096 {
		l := len(s.blobs)
		s.blobMu.Unlock()
		s.conf.Log.Error("too many blobs pending", "n", l)
		return
	}
	if s.blobs == nil {
		s.blobs = make(map[uint64][]byte, len(hashes))
	}
	for i := range hashes {
		s.blobs[hashes[i]] = blobs[i]
	}
	s.blobMu.Unlock()

	var rawBytes []byte
	if len(blockEntities) == 0 {
		rawBytes = []byte{0}
	} else {
		// Length of 1 byte for the border block count.
		raw := bytes.NewBuffer(make([]byte, 1, 32))
		enc := nbt.NewEncoderWithEncoding(raw, nbt.NetworkLittleEndian)
		for bp, b := range blockEntities {
			if n, ok := b.(world.NBTer); ok {
				d := n.EncodeNBT()
				d["x"], d["y"], d["z"] = int32(bp[0]), int32(bp[1]), int32(bp[2])
				_ = enc.Encode(d)
			}
		}
		rawBytes = raw.Bytes()
	}

	s.writePacket(&packet.LevelChunk{
		Dimension:     s.dimensionID(dim),
		Position:      protocol.ChunkPos{pos.X(), pos.Z()},
		SubChunkCount: count,
		CacheEnabled:  true,
		BlobHashes:    hashes,
		RawPayload:    rawBytes,
	})
}

// sendNetworkChunk sends a network encoded chunk to the client.
func (s *Session) sendNetworkChunk(pos world.ChunkPos, dim world.Dimension, c *chunk.Chunk, blockEntities map[cube.Pos]world.Block) {
	if subChunkRequests {
		s.writePacket(&packet.LevelChunk{
			Dimension:     s.dimensionID(dim),
			SubChunkCount: 0,
			Position:      protocol.ChunkPos(pos),
			SubChunkLimit: protocol.Option(int32(c.HighestFilledSubChunk())),
			RawPayload:    append(chunk.EncodeBiomes(c, chunk.NetworkEncoding), 0),
		})
		return
	}

	data := chunk.Encode(c, chunk.NetworkEncoding)
	totalLen := len(data.Biomes) + 1
	for _, sub := range data.SubChunks {
		totalLen += len(sub)
	}
	var rawPayload []byte
	if len(blockEntities) == 0 {
		rawPayload = make([]byte, totalLen)
		off := 0
		for _, sub := range data.SubChunks {
			off += copy(rawPayload[off:], sub)
		}
		off += copy(rawPayload[off:], data.Biomes)
		rawPayload[off] = 0
	} else {
		chunkBuf := bytes.NewBuffer(make([]byte, 0, totalLen+32))
		for _, sub := range data.SubChunks {
			_, _ = chunkBuf.Write(sub)
		}
		_, _ = chunkBuf.Write(data.Biomes)
		// Length of 1 byte for the border block count.
		chunkBuf.WriteByte(0)

		enc := nbt.NewEncoderWithEncoding(chunkBuf, nbt.NetworkLittleEndian)
		for bp, b := range blockEntities {
			if n, ok := b.(world.NBTer); ok {
				d := n.EncodeNBT()
				d["x"], d["y"], d["z"] = int32(bp[0]), int32(bp[1]), int32(bp[2])
				_ = enc.Encode(d)
			}
		}
		rawPayload = chunkBuf.Bytes()
	}

	s.writePacket(&packet.LevelChunk{
		Dimension:     s.dimensionID(dim),
		Position:      protocol.ChunkPos{pos.X(), pos.Z()},
		SubChunkCount: uint32(len(data.SubChunks)),
		RawPayload:    rawPayload,
	})
}

// trackBlob attempts to track the given blob. If the player has too many pending blobs, it returns false and closes the
// connection.
func (s *Session) trackBlob(hash uint64, blob []byte) bool {
	s.blobMu.Lock()
	if l := len(s.blobs); l > 4096 {
		s.blobMu.Unlock()
		s.conf.Log.Error("too many blobs pending", "n", l)
		return false
	}
	if s.blobs == nil {
		s.blobs = make(map[uint64][]byte)
	}
	s.blobs[hash] = blob
	s.blobMu.Unlock()
	return true
}
