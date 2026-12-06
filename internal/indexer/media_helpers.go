package indexer

import "strings"

func isLanguageMatch(detected, target string) bool {
	detected = strings.ToLower(detected)
	target = strings.ToLower(target)

	if detected == target {
		return true
	}

	if detected == "multi" || detected == "dual" {
		return true
	}

	if target == "english" {
		return detected == "eng" || detected == "english" || detected == ""
	}

	return false
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
