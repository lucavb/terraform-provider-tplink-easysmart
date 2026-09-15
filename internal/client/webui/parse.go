package webui

import "fmt"

// Page-model munging helpers shared by client.go, qos.go, and switching.go.

func firstString(value any) string {
	values := stringSlice(value)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func stringSlice(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}

	out := make([]string, 0, len(items))
	for _, item := range items {
		str, ok := item.(string)
		if !ok {
			continue
		}
		out = append(out, str)
	}
	return out
}

func intSlice(value any) []int {
	items, ok := value.([]any)
	if !ok {
		return nil
	}

	out := make([]int, 0, len(items))
	for _, item := range items {
		out = append(out, intValue(item))
	}
	return out
}

func intValue(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	default:
		return 0
	}
}

func intAt(values []int, idx int) int {
	if idx < 0 || idx >= len(values) {
		return 0
	}
	return values[idx]
}

func stringAt(values []string, idx int) string {
	if idx < 0 || idx >= len(values) {
		return ""
	}
	return values[idx]
}

func containsPort(ports []int, port int) bool {
	for _, candidate := range ports {
		if candidate == port {
			return true
		}
	}
	return false
}

func overlappingPorts(left []int, right []int) bool {
	for _, port := range left {
		if containsPort(right, port) {
			return true
		}
	}
	return false
}

func portSettingBoolValue(value *bool) string {
	if value == nil {
		return "7"
	}
	if *value {
		return "1"
	}
	return "0"
}

func portSettingIntValue(value *int) string {
	if value == nil {
		return "7"
	}
	return fmt.Sprintf("%d", *value)
}
