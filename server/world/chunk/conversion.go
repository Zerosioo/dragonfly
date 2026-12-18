package chunk

import (
	"bytes"
	_ "embed"
	"maps"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// legacyBlockEntry represents a block entry used in versions prior to 1.13.
type legacyBlockEntry struct {
	Name string `nbt:"name"`
	Meta int16  `nbt:"meta"`
}

var (
	//go:embed legacy_states.nbt
	legacyMappingsData []byte
	// legacyMappings allows simple conversion from a legacy block entry to a new one.
	legacyMappings = make(map[legacyBlockEntry]blockEntry)
)

// upgradeLegacyEntry upgrades a legacy block entry to a new one.
func upgradeLegacyEntry(name string, meta int16) (blockEntry, bool) {
	entry, ok := legacyMappings[legacyBlockEntry{Name: name, Meta: meta}]
	if !ok {
		// Also try cases where the meta should be disregarded.
		entry, ok = legacyMappings[legacyBlockEntry{Name: name}]
	}
	return entry, ok
}

// init creates conversions for each legacy and alias entry.
func init() {
	var entry struct {
		Legacy  legacyBlockEntry `nbt:"legacy"`
		Updated blockEntry       `nbt:"updated"`
	}
	internStr := make(map[string]string, 1024)
	intern := func(s string) string {
		if v, ok := internStr[s]; ok {
			return v
		}
		internStr[s] = s
		return s
	}
	emptyState := map[string]any{}
	byName := make(map[string][]map[string]any, 512)

	dec := nbt.NewDecoder(bytes.NewBuffer(legacyMappingsData))
	for {
		if err := dec.Decode(&entry); err != nil {
			break
		}
		entry.Legacy.Name = intern(entry.Legacy.Name)
		entry.Updated.Name = intern(entry.Updated.Name)
		if len(entry.Updated.State) == 0 {
			entry.Updated.State = emptyState
		} else {
			var found map[string]any
			for _, candidate := range byName[entry.Updated.Name] {
				if maps.Equal(candidate, entry.Updated.State) {
					found = candidate
					break
				}
			}
			if found != nil {
				entry.Updated.State = found
			} else {
				interned := make(map[string]any, len(entry.Updated.State))
				for k, v := range entry.Updated.State {
					ik := intern(k)
					if sv, ok := v.(string); ok {
						v = intern(sv)
					}
					interned[ik] = v
				}
				entry.Updated.State = interned
				byName[entry.Updated.Name] = append(byName[entry.Updated.Name], interned)
			}
		}
		legacyMappings[entry.Legacy] = entry.Updated
	}
}
