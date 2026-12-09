package discord

import (
	"testing"

	"github.com/tackish/pigeon-claw/provider"
)

func TestCompactSummary(t *testing.T) {
	cases := []struct {
		r    provider.CompactResult
		want string
	}{
		{provider.CompactResult{Before: 49598, After: 15213}, "🗜 Claude 세션을 압축했습니다: 49.6k → 15.2k 토큰. 대화는 요약으로 이어집니다."},
		{provider.CompactResult{Before: 120000}, "🗜 Claude 세션을 압축했습니다 (압축 전 120.0k 토큰). 대화는 요약으로 이어집니다."},
		{provider.CompactResult{}, "🗜 Claude 세션을 압축했습니다. 대화는 요약으로 이어집니다."},
	}
	for _, c := range cases {
		if got := compactSummary("Claude", c.r); got != c.want {
			t.Errorf("got %q\nwant %q", got, c.want)
		}
	}
}
