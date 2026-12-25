// Package textutil has text helpers shared by the framework and its CLI.
package textutil

import "sort"

// Closest returns the name most similar to s, or "" when none is close.
func Closest(s string, names []string) string {
	best, dist := "", 3 // up to two changes
	sort.Strings(names)
	for _, n := range names {
		if d := editDistance(s, n); d < dist && d < len(s) {
			best, dist = n, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := prev
			if a[i-1] != b[j-1] {
				cost++
			}
			prev = row[j]
			row[j] = min(cost, row[j]+1, row[j-1]+1)
		}
	}
	return row[len(b)]
}
