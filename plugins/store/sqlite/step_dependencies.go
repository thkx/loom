package sqlite

import (
	"encoding/json"
	"fmt"
	"strings"
)

const stepDependencyFormatLegacyCSV = "legacy_csv"
const stepDependencyFormatJSONArray = "json_array"

func encodeStepDependencies(dependencies []string) (string, error) {
	if dependencies == nil {
		dependencies = []string{}
	}
	encoded, err := json.Marshal(dependencies)
	if err != nil {
		return "", fmt.Errorf("encode step dependencies: %w", err)
	}
	return string(encoded), nil
}

func decodeStepDependencies(stepID, encoded, format string) ([]string, error) {
	switch format {
	case stepDependencyFormatLegacyCSV:
		if encoded == "" {
			return []string{}, nil
		}
		return strings.Split(encoded, ","), nil
	case stepDependencyFormatJSONArray:
		var dependencies []string
		if err := json.Unmarshal([]byte(encoded), &dependencies); err != nil {
			return nil, fmt.Errorf("decode dependencies for step %q: %w", stepID, err)
		}
		if dependencies == nil {
			return nil, fmt.Errorf("decode dependencies for step %q: expected JSON array, got null", stepID)
		}
		return dependencies, nil
	default:
		return nil, fmt.Errorf("step %q has unknown dependency format %q", stepID, format)
	}
}

func equalStepDependencies(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
