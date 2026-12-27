package nbtx

import (
	"fmt"
	"reflect"
	"sort"
)

// Difference is one expected NBT value that was absent or different in readback.
type Difference struct {
	Path     string
	Expected any
	Actual   any
}

func (d Difference) String() string {
	return fmt.Sprintf("%s: expected %s (%T), got %s (%T)", d.Path, Dump(d.Expected), d.Expected, Dump(d.Actual), d.Actual)
}

// CompareSubset compares fields present in expected against a server readback.
// It ignores fields listed in ignore at every compound level (runtime counters,
// coordinates and ids normally differ legitimately). Lists remain ordered.
func CompareSubset(expected, actual map[string]any, ignore map[string]bool) []Difference {
	var out []Difference
	compareValue("", expected, actual, ignore, &out)
	return out
}

func compareValue(path string, want, got any, ignore map[string]bool, out *[]Difference) {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			*out = append(*out, Difference{path, want, got})
			return
		}
		keys := make([]string, 0, len(w))
		for k := range w {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := w[k]
			if ignore[k] {
				continue
			}
			p := k
			if path != "" {
				p = path + "." + k
			}
			gv, exists := g[k]
			if !exists {
				*out = append(*out, Difference{p, v, "<missing>"})
				continue
			}
			compareValue(p, v, gv, ignore, out)
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			*out = append(*out, Difference{path, want, got})
			return
		}
		for i := range w {
			compareValue(fmt.Sprintf("%s[%d]", path, i), w[i], g[i], ignore, out)
		}
	default:
		if !nbtNumbersEqual(want, got) {
			*out = append(*out, Difference{path, want, got})
		}
	}
}

func nbtNumbersEqual(a, b any) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if !va.IsValid() || !vb.IsValid() {
		return !va.IsValid() && !vb.IsValid()
	}
	isNum := func(k reflect.Kind) bool {
		return (k >= reflect.Int && k <= reflect.Uint64) || k == reflect.Float32 || k == reflect.Float64
	}
	if isNum(va.Kind()) && isNum(vb.Kind()) {
		// Keep 64-bit longs exact. Converting them through float64 would lose
		// low bits and could wrongly accept a corrupted world/entity id.
		if isInteger(va.Kind()) && isInteger(vb.Kind()) {
			if isSigned(va.Kind()) && isSigned(vb.Kind()) {
				return va.Int() == vb.Int()
			}
			if !isSigned(va.Kind()) && !isSigned(vb.Kind()) {
				return va.Uint() == vb.Uint()
			}
			if isSigned(va.Kind()) {
				return va.Int() >= 0 && uint64(va.Int()) == vb.Uint()
			}
			return vb.Int() >= 0 && va.Uint() == uint64(vb.Int())
		}
		// Mixed integer/float or float/float: compare numerically.
		af, _ := nbtFloat(va)
		bf, _ := nbtFloat(vb)
		return af == bf
	}
	return reflect.DeepEqual(a, b)
}

func isInteger(k reflect.Kind) bool {
	return (k >= reflect.Int && k <= reflect.Int64) || (k >= reflect.Uint && k <= reflect.Uint64)
}

func isSigned(k reflect.Kind) bool { return k >= reflect.Int && k <= reflect.Int64 }

func nbtFloat(v reflect.Value) (float64, bool) {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(v.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(v.Uint()), true
	case reflect.Float32, reflect.Float64:
		return v.Float(), true
	}
	return 0, false
}
