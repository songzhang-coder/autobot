package store

import (
	"reflect"
	"testing"
)

// P45-B：插槽列表的清洗规则（去空白、丢空项、按首次出现去重）过去在
// ParseChannelSlots 与 EncodeChannelSlots 各写一遍；拆分时收敛为
// normalizeChannelSlots，避免两处规则漂移。
func TestNormalizeChannelSlots(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []string
		want []string
	}{
		{name: "empty", in: nil, want: nil},
		{name: "trims and drops blanks", in: []string{" a/b ", "", "   ", "c/d"}, want: []string{"a/b", "c/d"}},
		{name: "dedupes keeping first order", in: []string{"a/b", "c/d", "a/b", " e/f "}, want: []string{"a/b", "c/d", "e/f"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeChannelSlots(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("normalizeChannelSlots(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
