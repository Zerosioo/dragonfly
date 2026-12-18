package chunk

import (
	"testing"

	"github.com/df-mc/dragonfly/server/block/cube"
)

func TestPalettedStorageOffsetAllWidths(t *testing.T) {
	for _, bpi := range []paletteSize{1, 2, 3, 4, 5, 6, 8, 16} {
		s := newPalettedStorage(make([]uint32, bpi.uint32s()), newPalette(bpi, []uint32{0}))
		for x := byte(0); x < 16; x++ {
			for y := byte(0); y < 16; y++ {
				for z := byte(0); z < 16; z++ {
					gotWord, gotBit := s.paletteOffset(x, y, z)
					offset := ((uint16(x) << 8) | (uint16(z) << 4) | uint16(y)) * uint16(s.bitsPerIndex)
					wantWord, wantBit := offset/s.filledBitsPerIndex, offset%s.filledBitsPerIndex
					if gotWord != wantWord || gotBit != wantBit {
						t.Fatalf("bpi=%d (%d,%d,%d): got (%d,%d), want (%d,%d)", bpi, x, y, z, gotWord, gotBit, wantWord, wantBit)
					}
				}
			}
		}
	}
}

type mockLightReg struct{}

func (mockLightReg) AirRuntimeID() uint32                      { return 10 }
func (mockLightReg) BlockCount() int                           { return 11 }
func (mockLightReg) FilteringBlock(rid uint32) uint8           { if rid == 10 { return 0 }; if rid == 3 { return 3 }; return 15 }
func (mockLightReg) LightBlock(rid uint32) uint8               { if rid == 2 { return 14 }; return 0 }
func (mockLightReg) RandomTickBlock(uint32) bool               { return false }
func (mockLightReg) LiquidBlock(uint32) bool                   { return false }
func (mockLightReg) LiquidDisplacingBlock(uint32) bool         { return false }
func (mockLightReg) NBTBlock(uint32) bool                      { return false }
func (mockLightReg) RuntimeIDToState(uint32) (string, map[string]any, bool) { return "minecraft:air", nil, true }
func (mockLightReg) StateToRuntimeID(string, map[string]any) (uint32, bool) { return 0, true }
func (mockLightReg) DefaultProperties(string) (map[string]any, bool)         { return nil, true }
func (mockLightReg) HashToRuntimeID(uint32) (uint32, bool)                 { return 0, true }
func (mockLightReg) RuntimeIDToHash(uint32) (uint32, bool)                 { return 0, true }

func TestFillFlatAndHeightMapEquivalence(t *testing.T) {
	r := cube.Range{-64, 319}
	layers := []uint32{1, 2, 3, 1}
	biome := uint32(5)

	got := New(mockLightReg{}, r)
	got.FillFlat(layers, biome)
	LightArea([]*Chunk{got}, 0, 0).Fill()

	want := New(mockLightReg{}, r)
	minY, maxY := int16(r.Min()), int16(r.Max())
	n := int16(len(layers))
	for x := range uint8(16) {
		for z := range uint8(16) {
			for y := int16(0); y <= maxY; y++ {
				if y < n {
					want.SetBlock(x, minY+y, z, 0, layers[n-y-1])
				}
				want.SetBiome(x, minY+y, z, biome)
			}
		}
	}
	LightArea([]*Chunk{want}, 0, 0).Fill()

	if !got.Equals(want) {
		t.Fatal("FillFlat chunk blocks do not match SetBlock reference")
	}
	gotHM, wantHM := got.HeightMap(), want.HeightMap()
	for x := uint8(0); x < 16; x++ {
		for z := uint8(0); z < 16; z++ {
			if gotHM.At(x, z) != wantHM.At(x, z) {
				t.Fatalf("heightmap mismatch at (%d,%d): got %d, want %d", x, z, gotHM.At(x, z), wantHM.At(x, z))
			}
			for y := r[0]; y <= r[1]; y++ {
				if got.Biome(x, int16(y), z) != want.Biome(x, int16(y), z) {
					t.Fatalf("biome mismatch at (%d,%d,%d): got %d, want %d", x, y, z, got.Biome(x, int16(y), z), want.Biome(x, int16(y), z))
				}
				if got.SkyLight(x, int16(y), z) != want.SkyLight(x, int16(y), z) {
					t.Fatalf("skylight mismatch at (%d,%d,%d): got %d, want %d", x, y, z, got.SkyLight(x, int16(y), z), want.SkyLight(x, int16(y), z))
				}
				if got.BlockLight(x, int16(y), z) != want.BlockLight(x, int16(y), z) {
					t.Fatalf("blocklight mismatch at (%d,%d,%d): got %d, want %d", x, y, z, got.BlockLight(x, int16(y), z), want.BlockLight(x, int16(y), z))
				}
			}
		}
	}
}
