package blockmap

import (
	"fmt"
	"strings"
)

// CompleteBedrockStates fills missing required Bedrock states using the current
// 1.21.130 mapping table. Legacy BDX/schematic converters often know the block
// name but omit states that the server requires (bed direction/head/occupied,
// anvil cardinal_direction, bell attachment/toggle, wall/fence connection
// states, ...). We only add missing keys when a compatible current variant
// exists; supplied states are never overwritten.
func CompleteBedrockStates(name string, states map[string]any) map[string]any {
	load()
	if mapping == nil || name == "" {
		return states
	}
	base := strings.TrimPrefix(name, "minecraft:")
	if canonical := CanonicalCommandBlockID(base); canonical != "" {
		base = canonical
	}
	if i := strings.IndexByte(base, '['); i >= 0 {
		base = base[:i]
	}
	// Levers use lever_direction, not facing_direction/direction. Legacy MCEdit
	// and old BDX numeric states 0..7 map one-to-one to the eight Bedrock
	// direction names. Leaving facing_direction makes the state illegal and the
	// lever falls back to default orientation; normalize it before matching.
	if base == "lever" {
		fixed := make(map[string]any, len(states)+1)
		for k, v := range states {
			fixed[k] = v
		}
		var raw any
		has := false
		for _, k := range []string{"facing_direction", "direction", "lever_direction"} {
			if v, ok := fixed[k]; ok {
				raw = v
				has = true
				if k != "lever_direction" {
					delete(fixed, k)
				}
				break
			}
		}
		if has {
			if d, ok := leverDirectionFromValue(raw); ok {
				fixed["lever_direction"] = d
			}
		}
		states = fixed
	}
	want := make(map[string]string, len(states))
	for k, v := range states {
		want[normalizeStateKey(k)] = normalizeStateValueForMatch(v)
	}
	for _, b := range mapping.RIDToMCBlock {
		if b == nil || strings.TrimPrefix(b.Name, "minecraft:") != base {
			continue
		}
		props := make(map[string]string, len(b.Properties))
		for k, v := range b.Properties {
			props[normalizeStateKey(k)] = normalizeStateValueForMatch(v)
		}
		ok := true
		for k, v := range want {
			if pv, exists := props[k]; !exists || pv != v {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		// This is the first compatible current variant: add every state key it
		// has which the legacy file did not provide.
		out := make(map[string]any, len(states)+len(b.Properties))
		for k, v := range states {
			out[k] = v
			for pk, pv := range b.Properties {
				if normalizeStateKey(pk) == normalizeStateKey(k) {
					out[k] = coerceStateValue(v, pv)
					break
				}
			}
		}
		have := make(map[string]bool, len(states))
		for k := range states {
			have[normalizeStateKey(k)] = true
		}
		for k, v := range b.Properties {
			if !have[normalizeStateKey(k)] {
				out[k] = v
			}
		}
		return out
	}
	// No exact variant matched. Legacy BDX often carries an obsolete key such
	// as direction=0 on an anvil. Use the first current variant, translate the
	// common direction alias, and drop keys unknown to the current table so the
	// generated command is not rejected for an illegal state name.
	for _, b := range mapping.RIDToMCBlock {
		if b == nil || strings.TrimPrefix(b.Name, "minecraft:") != base || len(b.Properties) == 0 {
			continue
		}
		out := make(map[string]any, len(b.Properties))
		for k, def := range b.Properties {
			nk := normalizeStateKey(k)
			if nk == "cardinal_direction" {
				if v, ok := states["direction"]; ok {
					out[k] = legacyDirection(v)
					continue
				}
				if v, ok := states["minecraft:direction"]; ok {
					out[k] = legacyDirection(v)
					continue
				}
			}
			found := false
			for sk, sv := range states {
				if normalizeStateKey(sk) == nk {
					out[k] = coerceStateValue(sv, def)
					found = true
					break
				}
			}
			if !found {
				out[k] = def
			}
		}
		return out
	}
	// GodCraft 1.21.130+ names not yet present in the runtime mapping are
	// completed by family: colored wool/concrete stairs & slabs share the
	// state schema of oak_stairs/oak_slab; poplar blocks mirror their oak
	// counterparts. This keeps commands syntactically complete until the
	// runtime table itself is regenerated.
	if defaults, ok := syntheticDefaults(base); ok {
		out := make(map[string]any, len(states)+len(defaults))
		for k, v := range states {
			out[k] = v
		}
		for k, v := range defaults {
			nk := normalizeStateKey(k)
			found := false
			for sk := range states {
				if normalizeStateKey(sk) == nk {
					found = true
					break
				}
			}
			if !found {
				out[k] = v
			}
		}
		return out
	}
	return states
}

func mappingProps(name string) (map[string]any, bool) {
	for _, b := range mapping.RIDToMCBlock {
		if b != nil && strings.TrimPrefix(b.Name, "minecraft:") == name {
			return b.Properties, true
		}
	}
	return nil, false
}

func syntheticDefaults(base string) (map[string]any, bool) {
	switch {
	case strings.HasSuffix(base, "_double_slab"):
		return map[string]any{"minecraft:vertical_half": "bottom"}, true
	case strings.HasSuffix(base, "_slab"):
		return map[string]any{"minecraft:vertical_half": "bottom"}, true
	case strings.HasSuffix(base, "_stairs"):
		return map[string]any{"upside_down_bit": 0, "weirdo_direction": 0}, true
	}
	analog := ""
	if strings.HasPrefix(base, "stripped_poplar_") {
		analog = "stripped_oak_" + strings.TrimPrefix(base, "stripped_poplar_")
	} else if strings.HasPrefix(base, "poplar_") {
		analog = "oak_" + strings.TrimPrefix(base, "poplar_")
	} else if strings.HasSuffix(base, "_poplar_leaves") {
		analog = "oak_leaves"
	} else if base == "red_shrub" || base == "shelf_mushroom" {
		return map[string]any{}, true
	}
	if analog != "" {
		if props, ok := mappingProps(analog); ok {
			// Return a copy; CompleteBedrockStates writes into/defaults only.
			out := make(map[string]any, len(props))
			for k, v := range props {
				out[k] = v
			}
			return out, true
		}
	}
	return nil, false
}

// coerceStateValue matches the value type used by the current Bedrock mapping.
// Legacy files often use JSON true/false for numeric 0/1 bit states (for
// example note_block powered_bit or azalea_leaves persistent_bit). Bedrock
// commands reject the words true/false there and require 0/1.
func coerceStateValue(v, def any) any {
	switch def.(type) {
	case bool:
		switch x := v.(type) {
		case bool:
			return x
		case string:
			return x == "true" || x == "1"
		default:
			return normalizeStateValueForMatch(v) == "1"
		}
	case uint8, int8, uint16, int16, uint32, int32, uint64, int64, int:
		switch x := v.(type) {
		case bool:
			if x {
				return 1
			}
			return 0
		case string:
			if x == "true" {
				return 1
			}
			if x == "false" {
				return 0
			}
		}
	}
	return v
}

// legacyDirection converts numeric legacy facing values (or a string value)
// to Bedrock's cardinal_direction enum.
func legacyDirection(v any) any {
	if s, ok := v.(string); ok {
		return strings.ToLower(strings.TrimSpace(s))
	}
	n := 0
	switch x := v.(type) {
	case bool:
		if x {
			n = 1
		}
	case float64:
		n = int(x)
	case float32:
		n = int(x)
	case int:
		n = x
	case int32:
		n = int(x)
	case int64:
		n = int(x)
	case uint8:
		n = int(x)
	case uint32:
		n = int(x)
	case uint64:
		n = int(x)
	default:
		if _, err := fmt.Sscanf(fmt.Sprint(v), "%d", &n); err != nil {
			return "south"
		}
	}
	switch n & 3 {
	case 0:
		return "south"
	case 1:
		return "west"
	case 2:
		return "north"
	default:
		return "east"
	}
}

func normalizeStateKey(k string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(k), "minecraft:"))
}

var leverDirections = []string{"down_east_west", "east", "west", "south", "north", "up_north_south", "up_east_west", "down_north_south"}

func leverDirectionFromValue(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		s := strings.ToLower(strings.Trim(strings.TrimSpace(x), `"`))
		for _, n := range leverDirections {
			if s == n {
				return s, true
			}
		}
		var idx int
		if _, err := fmt.Sscanf(s, "%d", &idx); err == nil && idx >= 0 && idx < len(leverDirections) {
			return leverDirections[idx], true
		}
	case bool:
		if x {
			return leverDirections[1], true
		}
		return leverDirections[0], true
	default:
		var idx int
		if _, err := fmt.Sscanf(fmt.Sprint(v), "%d", &idx); err == nil && idx >= 0 && idx < len(leverDirections) {
			return leverDirections[idx], true
		}
	}
	return "", false
}

func normalizeStateValueForMatch(v any) string {
	switch x := v.(type) {
	case bool:
		if x {
			return "1"
		}
		return "0"
	case float32:
		return fmt.Sprintf("%.6g", x)
	case float64:
		return fmt.Sprintf("%.6g", x)
	default:
		return strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
	}
}
