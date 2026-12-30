package modeldetector

import (
	"math"
	"strings"
	"testing"
)

func TestParseNumbersCompatibility(t *testing.T) {
	tests := []struct {
		text string
		want []int
	}{
		{"1, 2, 3", []int{1, 2, 3}},
		{"说明 1,2,3\n下一行 4,5", []int{1, 2, 3}},
		{"-1, 0, 356, 1.5", []int{1, 1, 5}},
		{"1,2,3 字母 4,5,6", []int{1, 2, 3}},
		{"没有数字", []int{}},
	}
	for _, test := range tests {
		got := ParseNumbers(test.text)
		if len(got) != len(test.want) {
			t.Fatalf("ParseNumbers(%q) = %v, want %v", test.text, got, test.want)
		}
		for index := range got {
			if got[index] != test.want[index] {
				t.Fatalf("ParseNumbers(%q) = %v, want %v", test.text, got, test.want)
			}
		}
	}
}

func TestGenerateChallenges(t *testing.T) {
	challenges := GenerateChallenges(6)
	if len(challenges) != 6 {
		t.Fatalf("got %d challenges", len(challenges))
	}
	seen := make(map[int]bool)
	for index, challenge := range challenges {
		length := intValue(challenge["expected_count"])
		if length < 308 || length > 342 || seen[length] {
			t.Fatalf("invalid or duplicate length %d", length)
		}
		seen[length] = true
		if !strings.HasPrefix(stringValue(challenge["id"]), "probe-") {
			t.Fatalf("invalid challenge ID at %d", index)
		}
	}
}

func TestJSSimilarity(t *testing.T) {
	left := make([]int, Dimension)
	right := make([]int, Dimension)
	left[0], left[1] = 2, 1
	right[0], right[1] = 2, 1
	const expected = 0.03926974013915496 // Python fingerprint.js_similarity reference value.
	if similarity := JSSimilarity(left, right); math.Abs(similarity-expected) > 1e-14 {
		t.Fatalf("similarity = %.17g, want %.17g", similarity, expected)
	}
}
