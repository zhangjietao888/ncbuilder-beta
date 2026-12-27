package blockmap

import "strings"

// BooleanStateProperty identifies Bedrock block properties whose command
// representation is true/false. The legacy Phoenix mapping stores every
// default as an integer, so this schema is applied when the mapping is loaded
// and again when states are coerced. Keeping the declaration here gives the
// mapping a real bool type instead of leaving every caller to guess from text.
func BooleanStateProperty(key string) bool {
	switch key {
	case "waterlogged", "hanging", "extinguished", "lit", "occupied", "snowy",
		"signal_fire", "deprecated", "conditional", "powered", "open", "persistent":
		return true
	}
	// Bedrock *_bit flags (upside_down_bit, open_bit, head_piece_bit, ...)
	// are booleans. Multi-bit fields end in _bits and intentionally do not match.
	return strings.HasSuffix(key, "_bit")
}

// restoreBooleanTypes is called once after decoding the embedded mapping.
func restoreBooleanTypes(m *MappingIn) {
	for _, block := range m.RIDToMCBlock {
		if block == nil {
			continue
		}
		for key, value := range block.Properties {
			if BooleanStateProperty(key) {
				if n, ok := toInt(value); ok {
					block.Properties[key] = n != 0
				}
			}
		}
	}
}
