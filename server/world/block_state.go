package world

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unsafe"

	"github.com/cespare/xxhash/v2"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/segmentio/fasthash/fnv1a"
)

var (
	//go:embed block_states.nbt
	blockStateData []byte

	//go:embed data_driven_blocks.nbt
	dataDrivenBlockData []byte
	dataDrivenBlocks    []DataDrivenBlock
)

func init() {
	dec := nbt.NewDecoder(bytes.NewBuffer(blockStateData))

	internStr := make(map[string]string, 2048)
	intern := func(s string) string {
		if v, ok := internStr[s]; ok {
			return v
		}
		internStr[s] = s
		return s
	}
	emptyProps := map[string]any{}
	internProps := make(map[stateKey]map[string]any, 512)

	// Register all block states present in the block_states.nbt file. These are all possible options registered
	// blocks may encode to.
	for {
		var s BlockState
		if err := dec.Decode(&s); err != nil {
			break
		}
		s.Name = intern(s.Name)
		if len(s.Properties) == 0 {
			s.Properties = emptyProps
		} else {
			pk := stateKeyFor("", s.Properties)
			if existing, ok := internProps[pk]; ok && maps.Equal(existing, s.Properties) {
				s.Properties = existing
			} else {
				interned := make(map[string]any, len(s.Properties))
				for k, v := range s.Properties {
					ik := intern(k)
					if sv, ok := v.(string); ok {
						v = intern(sv)
					}
					interned[ik] = v
				}
				s.Properties = interned
				internProps[pk] = interned
			}
		}
		DefaultBlockRegistry.RegisterBlockState(s)
	}

	var m struct {
		Blocks []DataDrivenBlock `nbt:"blocks"`
	}
	if err := nbt.NewDecoderWithEncoding(bytes.NewBuffer(dataDrivenBlockData), nbt.LittleEndian).Decode(&m); err != nil {
		panic(err)
	}
	dataDrivenBlocks = m.Blocks
}

// DataDrivenBlock holds the name of a block and the components that define it.
type DataDrivenBlock struct {
	Name       string         `nbt:"name"`
	Components map[string]any `nbt:"components"`
}

// DataDrivenBlocks returns the vanilla data driven blocks. A client needs
// these to complete its block palette.
func DataDrivenBlocks() []DataDrivenBlock {
	return dataDrivenBlocks
}

// BlockState holds a combination of a name and properties, together with a version.
type BlockState struct {
	Name       string         `nbt:"name"`
	Properties map[string]any `nbt:"states"`
	Version    int32          `nbt:"version"`
}

// unknownBlock represents a block that has not yet been implemented. It is used for registering block
// states that haven't yet been added.
type unknownBlock struct {
	BlockState
	data map[string]any
}

// EncodeBlock ...
func (b unknownBlock) EncodeBlock() (string, map[string]any) {
	return b.Name, b.Properties
}

// Model ...
func (unknownBlock) Model() BlockModel {
	return unknownModel{}
}

// Hash ...
func (b unknownBlock) Hash() (uint64, uint64) {
	return 0, math.MaxUint64
}

// EncodeNBT ...
func (b unknownBlock) EncodeNBT() map[string]any {
	return maps.Clone(b.data)
}

// DecodeNBT ...
func (b unknownBlock) DecodeNBT(data map[string]any) any {
	b.data = maps.Clone(data)
	return b
}

// stateKey is a pointer-free 128-bit hash key for (name, properties) block states.
type stateKey struct {
	h1, h2 uint64
}

// stateHash is a struct used only as a fallback collision map key for block states.
type stateHash struct {
	name, properties string
}

// stateKeyFor computes the 128-bit stateKey for (name, properties) without heap allocations
// in the common case.
func stateKeyFor(name string, properties map[string]any) stateKey {
	var stackBuf [256]byte
	b := append(stackBuf[:0], name...)
	b = append(b, 0xff)

	n := len(properties)
	if n == 1 {
		for k, v := range properties {
			b = appendProperty(b, k, v)
		}
	} else if n > 1 {
		var keyBuf [16]string
		var keys []string
		if n <= len(keyBuf) {
			keys = keyBuf[:0]
		} else {
			keys = make([]string, 0, n)
		}
		for k := range properties {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			b = appendProperty(b, k, properties[k])
		}
	}
	return stateKey{
		h1: xxhash.Sum64(b),
		h2: fnv1a.HashBytes64(b),
	}
}

func appendProperty(b []byte, k string, val any) []byte {
	b = append(b, k...)
	b = append(b, 0)
	switch v := val.(type) {
	case bool:
		if v {
			return append(b, 1, 1)
		}
		return append(b, 1, 0)
	case uint8:
		// NBT decodes TAG_Byte booleans as uint8(0/1), whereas Go blocks return bool.
		return append(b, 1, v)
	case int32:
		b = append(b, 3)
		return binary.LittleEndian.AppendUint32(b, uint32(v))
	case string:
		b = append(b, 4)
		b = binary.LittleEndian.AppendUint16(b, uint16(len(v)))
		return append(b, v...)
	default:
		// If block encoding is broken, we want to find out as soon as possible. This saves a lot of time
		// debugging in-game.
		panic(fmt.Sprintf("invalid block property type %T for property %v", v, k))
	}
}

func propsEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok {
			return false
		}
		if va == vb {
			continue
		}
		switch xa := va.(type) {
		case bool:
			if xb, ok := vb.(uint8); ok && ((xa && xb == 1) || (!xa && xb == 0)) {
				continue
			}
		case uint8:
			if xb, ok := vb.(bool); ok && ((xb && xa == 1) || (!xb && xa == 0)) {
				continue
			}
		}
		return false
	}
	return true
}

// hashProperties produces a hash string for the block properties held by the BlockState.
func hashProperties(properties map[string]any) string {
	if len(properties) == 0 {
		return ""
	}
	keys := make([]string, 0, len(properties))
	for k := range properties {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var b strings.Builder
	for _, k := range keys {
		switch v := properties[k].(type) {
		case bool:
			if v {
				b.WriteByte(1)
			} else {
				b.WriteByte(0)
			}
		case uint8:
			b.WriteByte(v)
		case int32:
			a := *(*[4]byte)(unsafe.Pointer(&v))
			b.Write(a[:])
		case string:
			b.WriteString(v)
		default:
			panic(fmt.Sprintf("invalid block property type %T for property %v", v, k))
		}
	}

	return b.String()
}
