package world

import (
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/segmentio/fasthash/fnv1a"
)

func appendNetHashString(data []byte, str string) []byte {
	data = binary.LittleEndian.AppendUint16(data, uint16(len(str)))
	return append(data, str...)
}

// networkBlockHash produces the canonical "network block hash" for a (name, properties) block state.
// This hash is used for mapping network palette entries back to runtime IDs.
//
// The scratch slice is used to reduce allocations. The returned slice should be passed back in on subsequent calls to
// reuse the same backing array.
func networkBlockHash(name string, properties map[string]any, scratch []byte) (uint32, []byte) {
	if name == "minecraft:unknown" {
		return 0xfffffffe, scratch // -2
	}

	var keyBuf [16]string
	var keys []string
	if n := len(properties); n <= len(keyBuf) {
		keys = keyBuf[:0]
	} else {
		keys = make([]string, 0, n)
	}
	for k := range properties {
		keys = append(keys, k)
	}
	if len(keys) > 1 {
		slices.Sort(keys)
	}

	data := scratch[:0]
	data = append(data, 10, 0, 0) // compound

	data = append(data, 8) // string
	data = appendNetHashString(data, "name")
	data = appendNetHashString(data, name)

	data = append(data, 10) // compound
	data = appendNetHashString(data, "states")
	for _, k := range keys {
		v := properties[k]
		switch v := v.(type) {
		case string:
			data = append(data, 8) // string
			data = appendNetHashString(data, k)
			data = appendNetHashString(data, v)

		case uint8:
			data = append(data, 1) // tagByte
			data = appendNetHashString(data, k)
			data = append(data, byte(v))
		case int8:
			data = append(data, 1) // tagByte
			data = appendNetHashString(data, k)
			data = append(data, byte(v))
		case bool:
			b := byte(0)
			if v {
				b = 1
			}
			data = append(data, 1) // tagByte
			data = appendNetHashString(data, k)
			data = append(data, b)

		case uint16:
			data = append(data, 2) // tagInt16
			data = appendNetHashString(data, k)
			data = binary.LittleEndian.AppendUint16(data, uint16(v))
		case int16:
			data = append(data, 2) // tagInt16
			data = appendNetHashString(data, k)
			data = binary.LittleEndian.AppendUint16(data, uint16(v))

		case uint32:
			data = append(data, 3) // tagInt32
			data = appendNetHashString(data, k)
			data = binary.LittleEndian.AppendUint32(data, uint32(v))
		case int32:
			data = append(data, 3) // tagInt32
			data = appendNetHashString(data, k)
			data = binary.LittleEndian.AppendUint32(data, uint32(v))
		default:
			panic(fmt.Sprintf("unhandled nbt type: %T", v))
		}
	}
	data = append(data, 0, 0) // end, end

	return fnv1a.HashBytes32(data), data
}
