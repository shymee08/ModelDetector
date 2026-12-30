package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

const MaxBankSize = 32 << 20

type BankConfig struct {
	Label    string
	BankFile string
	DataFile string
	Custom   bool
}

type AnalysisOptions struct {
	OperatingPoint string
	TauAbs         *float64
	DomRival       *float64
	DomU           *float64
}

func AsMap(value any) (map[string]any, bool) {
	result, ok := value.(map[string]any)
	return result, ok
}

func AsMapDefault(value any) map[string]any {
	result, _ := AsMap(value)
	if result == nil {
		return map[string]any{}
	}
	return result
}

func ObjectSlice(value any) []map[string]any {
	switch items := value.(type) {
	case []map[string]any:
		return items
	case []any:
		result := make([]map[string]any, 0, len(items))
		for _, item := range items {
			if mapped, ok := AsMap(item); ok {
				result = append(result, mapped)
			}
		}
		return result
	default:
		return nil
	}
}

func StringValue(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

func IntValue(value any) int {
	switch number := value.(type) {
	case int:
		return number
	case int64:
		return int(number)
	case float64:
		return int(number)
	case json.Number:
		value, _ := number.Int64()
		return int(value)
	case string:
		var value int
		fmt.Sscan(strings.TrimSpace(number), &value)
		return value
	default:
		return 0
	}
}
