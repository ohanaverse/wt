package provider

import "strings"

// IsCloudTag reports whether tag names an ollama cloud model.
func IsCloudTag(tag string) bool {
	return strings.HasSuffix(tag, ":cloud") || strings.HasSuffix(tag, "-cloud")
}
