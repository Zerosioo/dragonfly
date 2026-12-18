package chunk

// lightNode packs (lx, ly, lz, level, isSky) into a pointer-free uint64:
// - bits 0..15:  lx (local X in [0, w*16))
// - bits 16..31: lz (local Z in [0, w*16))
// - bits 32..47: ly (local Y in [0, r.Height()])
// - bits 48..51: level (0..15)
// - bit  52:     isSky (1 = SkyLight, 0 = BlockLight)
type lightNode uint64

func packLightNode(lx, ly, lz int, level uint8, isSky bool) lightNode {
	var sky uint64
	if isSky {
		sky = 1 << 52
	}
	return lightNode(uint64(uint16(lx)) | (uint64(uint16(lz)) << 16) | (uint64(uint16(ly)) << 32) | (uint64(level&0xf) << 48) | sky)
}

// insertBlockLightNodes iterates over the chunk and looks for blocks that have a light level of at least 1.
// If one is found, a node is added for it to the node queue.
func (a *lightArea) insertBlockLightNodes(queue *lightQueue) {
	for cx := 0; cx < a.w; cx++ {
		for cz := 0; cz < a.w; cz++ {
			c := a.c[cx+cz*a.w]
			baseLX, baseLZ := cx<<4, cz<<4
			for index, sub := range c.sub {
				if !a.anyLightBlocks(sub) {
					continue
				}
				baseLY := index << 4
				for y := 0; y < 16; y++ {
					for x := 0; x < 16; x++ {
						for z := 0; z < 16; z++ {
							if level := a.lightEmitSub(sub, uint8(x), uint8(y), uint8(z)); level > 0 {
								queue.push(packLightNode(baseLX+x, baseLY+y, baseLZ+z, level, false))
							}
						}
					}
				}
			}
		}
	}
}

// anyLightBlocks checks if there are any blocks in the SubChunk passed that emit light.
func (a *lightArea) anyLightBlocks(sub *SubChunk) bool {
	for _, layer := range sub.storages {
		for _, id := range layer.palette.values {
			if a.br.LightBlock(id) != 0 {
				return true
			}
		}
	}
	return false
}

// insertSkyLightNodes iterates over the chunk and inserts a light node anywhere at the highest block in the
// chunk. In addition, any skylight above those nodes will be set to 15.
func (a *lightArea) insertSkyLightNodes(queue *lightQueue) {
	c := a.c[0]
	m := c.HeightMap()
	minY, maxY := a.r[0], a.r[1]
	highestY := minY
	for index := len(c.sub) - 1; index >= 0; index-- {
		if !c.sub[index].Empty() {
			highestY = int(c.SubY(int16(index))) + 15
			break
		}
	}

	for x := uint8(0); x < 16; x++ {
		for z := uint8(0); z < 16; z++ {
			height := int(m.At(x, z))
			highestNeighbour := int(m.HighestNeighbour(x, z))
			ly := height - minY
			if height <= maxY {
				// Only set light if we're not at the top of the world.
				c.sub[ly>>4].SetSkyLight(x, uint8(ly&15), z, 15)

				if height > minY {
					belowLY := ly - 1
					level := a.lightFilterSub(c.sub[belowLY>>4], x, uint8(belowLY&15), z)
					if level != 15 && level != 0 {
						// If we hit a block like water or leaves (something that diffuses but does not block light), we
						// need a node above this block regardless of the neighbours.
						queue.push(packLightNode(int(x), ly, int(z), 15, true))
					}
				}
			}
			for y := height; y < highestY; y++ {
				// We can do a bit of an optimisation here: We don't need to insert nodes if the neighbours are
				// lower than the current one, on the same Y level, or one level higher, because light in
				// this column can't spread below that anyway.
				nextY := y + 1
				nextLY := nextY - minY
				if nextY < highestNeighbour {
					queue.push(packLightNode(int(x), nextLY, int(z), 15, true))
					continue
				}
				// Fill the rest with full skylight.
				c.sub[nextLY>>4].SetSkyLight(x, uint8(nextLY&15), z, 15)
			}
		}
	}
}

// insertLightSpreadingNodes inserts light nodes into the node queue passed which, when propagated, will
// spread into the neighbouring chunks.
func (a *lightArea) insertLightSpreadingNodes(queue *lightQueue, isSky bool) {
	subCount := (a.r[1] >> 4) - (a.r[0] >> 4)
	for cu := 1; cu < a.w; cu++ {
		u := cu << 4
		for cv := 0; cv < a.w; cv++ {
			v := cv << 4
			caX := a.c[cu+cv*a.w]
			cbX := a.c[(cu-1)+cv*a.w]
			caZ := a.c[cv+cu*a.w]
			cbZ := a.c[cv+(cu-1)*a.w]

			for subIdx := 0; subIdx < subCount; subIdx++ {
				saX, sbX := caX.sub[subIdx], cbX.sub[subIdx]
				saZ, sbZ := caZ.sub[subIdx], cbZ.sub[subIdx]

				var addX, addZ bool
				if isSky {
					addX = &saX.skyLight[0] != &sbX.skyLight[0]
					addZ = &saZ.skyLight[0] != &sbZ.skyLight[0]
				} else {
					addX = &saX.blockLight[0] != &sbX.blockLight[0]
					addZ = &saZ.blockLight[0] != &sbZ.blockLight[0]
				}
				if !addX && !addZ {
					continue
				}

				baseLY := subIdx << 4
				for addV := 0; addV < 16; addV++ {
					for y := 0; y < 16; y++ {
						ly := baseLY + y
						uy := uint8(y)
						uv := uint8(addV)
						if addX {
							var la, lb uint8
							if isSky {
								la, lb = saX.SkyLight(0, uy, uv), sbX.SkyLight(15, uy, uv)
							} else {
								la, lb = saX.BlockLight(0, uy, uv), sbX.BlockLight(15, uy, uv)
							}
							if la != lb && la-1 != lb && lb-1 != la {
								if filter := a.lightFilterSub(sbX, 15, uy, uv) + 1; la > filter && la-filter > lb {
									queue.push(packLightNode(u-1, ly, v+addV, la-filter, isSky))
								} else if filter = a.lightFilterSub(saX, 0, uy, uv) + 1; lb > filter && lb-filter > la {
									queue.push(packLightNode(u, ly, v+addV, lb-filter, isSky))
								}
							}
						}
						if addZ {
							var la, lb uint8
							if isSky {
								la, lb = saZ.SkyLight(uv, uy, 0), sbZ.SkyLight(uv, uy, 15)
							} else {
								la, lb = saZ.BlockLight(uv, uy, 0), sbZ.BlockLight(uv, uy, 15)
							}
							if la != lb && la-1 != lb && lb-1 != la {
								if filter := a.lightFilterSub(sbZ, uv, uy, 15) + 1; la > filter && la-filter > lb {
									queue.push(packLightNode(v+addV, ly, u-1, la-filter, isSky))
								} else if filter = a.lightFilterSub(saZ, uv, uy, 0) + 1; lb > filter && lb-filter > la {
									queue.push(packLightNode(v+addV, ly, u, lb-filter, isSky))
								}
							}
						}
					}
				}
			}
		}
	}
}

func (a *lightArea) drain(queue *lightQueue) {
	maxXZ := a.w << 4
	maxLY := a.r[1] - a.r[0]
	for {
		n, ok := queue.pop()
		if !ok {
			return
		}
		lx := int(n & 0xffff)
		lz := int((n >> 16) & 0xffff)
		ly := int((n >> 32) & 0xffff)
		level := uint8((n >> 48) & 0xf)
		isSky := (n & (1 << 52)) != 0

		sub := a.c[(lx>>4)+(lz>>4)*a.w].sub[ly>>4]
		ux, uy, uz := uint8(lx&0xf), uint8(ly&0xf), uint8(lz&0xf)
		if isSky {
			if sub.SkyLight(ux, uy, uz) >= level {
				continue
			}
			sub.SetSkyLight(ux, uy, uz, level)
		} else {
			if sub.BlockLight(ux, uy, uz) >= level {
				continue
			}
			sub.SetBlockLight(ux, uy, uz, level)
		}
		if level == 1 {
			continue
		}

		if lx+1 < maxXZ {
			a.propagateNeighbourLocal(queue, isSky, level, lx+1, ly, lz)
		}
		if lx > 0 {
			a.propagateNeighbourLocal(queue, isSky, level, lx-1, ly, lz)
		}
		if ly < maxLY {
			a.propagateNeighbourLocal(queue, isSky, level, lx, ly+1, lz)
		}
		if ly > 0 {
			a.propagateNeighbourLocal(queue, isSky, level, lx, ly-1, lz)
		}
		if lz+1 < maxXZ {
			a.propagateNeighbourLocal(queue, isSky, level, lx, ly, lz+1)
		}
		if lz > 0 {
			a.propagateNeighbourLocal(queue, isSky, level, lx, ly, lz-1)
		}
	}
}

func (a *lightArea) propagateNeighbourLocal(queue *lightQueue, isSky bool, level uint8, lx, ly, lz int) {
	sub := a.c[(lx>>4)+(lz>>4)*a.w].sub[ly>>4]
	ux, uy, uz := uint8(lx&0xf), uint8(ly&0xf), uint8(lz&0xf)
	filter := a.lightFilterSub(sub, ux, uy, uz) + 1
	if level <= filter {
		return
	}
	nextLevel := level - filter
	var cur uint8
	if isSky {
		cur = sub.SkyLight(ux, uy, uz)
	} else {
		cur = sub.BlockLight(ux, uy, uz)
	}
	if cur < nextLevel {
		queue.push(packLightNode(lx, ly, lz, nextLevel, isSky))
	}
}
