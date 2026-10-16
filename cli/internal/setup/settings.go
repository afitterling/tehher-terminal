package setup

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Get reads a dotted key ("defaultLimits.memoryMB") from settings.
func Get(s Settings, key string) (any, bool) {
	var cur any = s
	for _, part := range strings.Split(key, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// Set parses value and stores it under a dotted key, converting it to the
// type the key already has (number, bool, list or string). Unknown keys are
// stored with a best guess: true/false → bool, a number → number, otherwise
// a string. Lists are comma-separated; an empty value clears a list.
func Set(s Settings, key, value string) error {
	parts := strings.Split(key, ".")
	m := s
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			if _, exists := m[p]; exists {
				return fmt.Errorf("%s is not an object", p)
			}
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	last := parts[len(parts)-1]
	v, err := convert(m[last], value)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	m[last] = v
	return nil
}

func convert(old any, value string) (any, error) {
	switch old.(type) {
	case bool:
		return strconv.ParseBool(value)
	case float64, json.Number:
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return nil, fmt.Errorf("want a number, got %q", value)
		}
		return f, nil
	case []any:
		return splitList(value), nil
	case map[string]any:
		return nil, fmt.Errorf("is an object; set its fields with key.field=value")
	case string:
		return value, nil
	}
	// Unknown or null: guess.
	if b, err := strconv.ParseBool(value); err == nil {
		return b, nil
	}
	if f, err := strconv.ParseFloat(value, 64); err == nil {
		return f, nil
	}
	return value, nil
}

func splitList(value string) []any {
	out := []any{}
	for _, p := range strings.Split(value, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Clone deep-copies settings (so the wizard can be cancelled).
func Clone(s Settings) Settings {
	b, _ := json.Marshal(s)
	out := Settings{}
	_ = json.Unmarshal(b, &out)
	return out
}

// Flatten lists every leaf as "dotted.key = value", sorted, for --show.
func Flatten(s Settings) []string {
	var out []string
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			for k, x := range m {
				key := k
				if prefix != "" {
					key = prefix + "." + k
				}
				walk(key, x)
			}
			return
		}
		out = append(out, prefix+" = "+Format(v))
	}
	walk("", s)
	sort.Strings(out)
	return out
}

// Format renders a value the way Set accepts it back.
func Format(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = Format(e)
		}
		return strings.Join(parts, ",")
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// StringList reads a list setting as strings.
func StringList(s Settings, key string) []string {
	v, _ := Get(s, key)
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		out = append(out, Format(e))
	}
	return out
}
